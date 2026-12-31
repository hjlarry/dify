package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Elasticsearch struct {
	Host, User, Password     string
	HuaweiHosts              string
	LindormTimeout           time.Duration
	Cloud                    bool
	CloudURL, APIKey, CA     string
	Port, TimeoutMS, Retries int
	RetryTimeout             bool
}

type elasticClient struct{ vectorHTTP }

func (c Elasticsearch) client() (elasticClient, error) {
	var bad elasticClient
	var ep domain.VectorEndpoint
	if c.Cloud {
		if c.CloudURL == "" || c.APIKey == "" {
			return bad, domain.ErrVectorRoute
		}
		ep.URL = c.CloudURL
		ep.Key = "ApiKey " + c.APIKey
	} else {
		if c.User == "" || c.Password == "" {
			return bad, domain.ErrVectorRoute
		}
		raw := c.Host
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.User != nil {
			return bad, domain.ErrVectorRoute
		}
		if u.Port() == "" {
			if c.Port < 1 || c.Port > 65535 {
				return bad, domain.ErrVectorRoute
			}
			u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(c.Port))
		}
		ep.URL = u.String()
		ep.Key = "Basic " + base64.StdEncoding.EncodeToString([]byte(c.User+":"+c.Password))
	}
	h, err := newVectorHTTP(ep, "Authorization", time.Duration(min(60000, max(1000, c.TimeoutMS)))*time.Millisecond)
	if err != nil {
		return bad, err
	}
	h.retries = min(2, max(0, c.Retries))
	h.retryTimeout = c.RetryTimeout
	if err = h.configureTLS(c.CA, ""); err != nil {
		return bad, err
	}
	return elasticClient{h}, nil
}

func (c Elasticsearch) Open() domain.OpenSpaceIndex {
	client, err := c.client()
	return func(context.Context, domain.SpaceIndex, bool) (domain.SpaceIndexClient, error) {
		if err != nil {
			return nil, err
		}
		return client, nil
	}
}
func (elasticClient) Close() error { return nil }

func esSpaceMapping(s domain.SpaceIndex) fields {
	props := fields{"generation_id": fields{"type": "keyword"}, "content_hash": fields{"type": "keyword"}}
	if s.Text() {
		analyzer := "whitespace"
		if s.Raw() {
			analyzer = "cjk"
		}
		props["text"] = fields{"type": "text", "analyzer": analyzer}
	} else {
		props["vector"] = fields{"type": "dense_vector", "dims": s.Dimension, "index": true, "similarity": "cosine", "index_options": fields{"type": "hnsw"}}
	}
	return fields{"dynamic": "strict", "properties": props}
}

type elasticMapping struct {
	Mappings struct {
		Source     struct{ Enabled *bool } `json:"_source"`
		Properties map[string]struct {
			Type, Analyzer, Similarity string
			Metric                     string
			Method                     struct {
				Name, Engine string
				Space        string `json:"space_type"`
			}
			Indexing        *bool
			Index           bool
			Dims, Dimension int
			Element         string `json:"element_type"`
		}
	}
}

func (m elasticMapping) valid(s domain.SpaceIndex) bool {
	p := m.Mappings.Properties
	if s.Text() {
		analyzer := "whitespace"
		if s.Raw() {
			analyzer = "cjk"
		}
		return p["text"].Type == "text" && p["text"].Analyzer == analyzer
	}
	v := p["vector"]
	src := m.Mappings.Source.Enabled
	return (src == nil || *src) && v.Type == "dense_vector" && v.Index && v.Similarity == "cosine" && v.Dims == s.Dimension && (v.Element == "" || v.Element == "float") && p["generation_id"].Type == "keyword" && p["content_hash"].Type == "keyword"
}

func (c elasticClient) Execute(ctx context.Context, index string, r domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
	if r.Scope.Dimension > 4096 || !collectionName.MatchString(index) {
		return nil, domain.ErrVectorRoute
	}
	path := "/" + index
	var info map[string]elasticMapping
	err := c.request(ctx, "GET", path+"/_mapping", nil, &info)
	if errors.Is(err, errNoCollection) {
		if r.Operation != "upsert" {
			return nil, nil
		}
		_ = c.request(ctx, "PUT", path, fields{"mappings": esSpaceMapping(r.Scope)}, nil)
		err = c.request(ctx, "GET", path+"/_mapping", nil, &info)
	}
	if err != nil || !info[index].valid(r.Scope) {
		return nil, domain.ErrVectorStore
	}
	out := &domain.SpaceIndexResult{}
	switch r.Operation {
	case "upsert", "delete":
		err = c.bulk(ctx, index, r)
		if err == nil && r.Operation == "delete" {
			var left []domain.SpacePoint
			left, err = c.get(ctx, index, r.IDs)
			if len(left) > 0 {
				err = domain.ErrVectorStore
			}
		}
	case "get":
		out.Points, err = c.get(ctx, index, r.IDs)
	case "search":
		out.Matches, err = c.search(ctx, index, r)
	default:
		return nil, domain.ErrVectorRoute
	}
	return out, err
}

func (c elasticClient) bulk(ctx context.Context, index string, r domain.SpaceRequest) error {
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	var ops []elasticOp
	if r.Operation == "upsert" {
		for _, p := range r.Points {
			ops = append(ops, elasticOp{"index", p.ID})
			_ = enc.Encode(fields{"index": fields{"_index": index, "_id": p.ID}})
			doc := fields{"generation_id": p.Generation, "content_hash": p.Hash}
			if r.Scope.Text() {
				doc["text"] = p.Text
			} else {
				doc["vector"] = p.Vector
			}
			if enc.Encode(doc) != nil {
				return domain.ErrVectorStore
			}
		}
	} else {
		for _, id := range r.IDs {
			ops = append(ops, elasticOp{"delete", id})
			_ = enc.Encode(fields{"delete": fields{"_index": index, "_id": id}})
		}
	}
	return c.writeBatch(ctx, ops, data.Bytes())
}

type elasticOp struct{ action, id string }

func (c elasticClient) writeBatch(ctx context.Context, ops []elasticOp, data []byte) error {
	return c.sendBatch(ctx, "/_bulk?refresh=wait_for", ops, data)
}

func (c elasticClient) sendBatch(ctx context.Context, path string, ops []elasticOp, data []byte) error {
	var batch struct {
		Items []map[string]struct {
			Status int
			ID     string `json:"_id"`
			Error  any
		}
	}
	err := c.send(ctx, "POST", path, "application/x-ndjson", data, &batch)
	if err != nil || len(batch.Items) != len(ops) {
		return domain.ErrVectorStore
	}
	for i, ack := range batch.Items {
		action := ops[i].action
		item, ok := ack[action]
		generated := action == "index" && ops[i].id == ""
		if !ok || len(ack) != 1 || item.ID == "" || item.ID != ops[i].id && !generated || item.Error != nil {
			return domain.ErrVectorStore
		}
		created := (action == "create" || action == "index") && item.Status == 201
		deleted := action == "delete" && (item.Status == 202 || item.Status == 404)
		if item.Status != 200 && !created && !deleted {
			return domain.ErrVectorStore
		}
	}
	return nil
}

func (c elasticClient) get(ctx context.Context, index string, ids []string) ([]domain.SpacePoint, error) {
	var resp struct {
		Docs []struct {
			ID    string `json:"_id"`
			Found *bool
			Error any
			Point domain.SpacePoint `json:"_source"`
		}
	}
	err := c.request(ctx, "POST", "/"+index+"/_mget", fields{"ids": ids}, &resp)
	if err != nil || len(resp.Docs) != len(ids) {
		return nil, domain.ErrVectorStore
	}
	points := []domain.SpacePoint{}
	for i, doc := range resp.Docs {
		if doc.Error != nil || doc.ID != ids[i] || doc.Found == nil {
			return nil, domain.ErrVectorStore
		}
		if *doc.Found {
			p := doc.Point
			p.ID = doc.ID
			points = append(points, p)
		}
	}
	return points, nil
}

func (c elasticClient) search(ctx context.Context, index string, r domain.SpaceRequest) ([]domain.SpaceMatch, error) {
	req := fields{"size": r.Limit, "_source": false}
	filter := fields{"ids": fields{"values": r.IDs}}
	if r.Scope.Text() {
		op := "and"
		if r.Scope.Raw() {
			op = "or"
		}
		match := fields{"match": fields{"text": fields{"query": r.Query, "operator": op}}}
		req["query"] = fields{"bool": fields{"must": []fields{match}, "filter": []fields{filter}}}
	} else {
		req["knn"] = fields{"field": "vector", "query_vector": r.Vector, "k": r.Limit, "num_candidates": max(100, r.Limit*4), "filter": filter}
	}
	var resp struct {
		Timeout bool                 `json:"timed_out"`
		Shards  struct{ Failed int } `json:"_shards"`
		Hits    struct {
			Hits []struct {
				ID    string   `json:"_id"`
				Score *float64 `json:"_score"`
			}
		}
	}
	err := c.request(ctx, "POST", "/"+index+"/_search?allow_partial_search_results=false", req, &resp)
	if err != nil || resp.Timeout || resp.Shards.Failed > 0 || resp.Hits.Hits == nil {
		return nil, domain.ErrVectorStore
	}
	var matches []domain.SpaceMatch
	for _, hit := range resp.Hits.Hits {
		if !r.Scope.Text() {
			if hit.Score == nil {
				return nil, domain.ErrVectorStore
			}
			*hit.Score = 2*(*hit.Score) - 1
		}
		matches = append(matches, domain.SpaceMatch{ID: hit.ID, Score: hit.Score})
	}
	return matches, nil
}
