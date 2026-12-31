package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// The 1.21.1 legacy driver stores the original Dify node ID as _id. Its
// mappings are independent of the external KnowledgeFS index contract.
type elasticIndex struct {
	elasticClient
	name, dataset, routing string
	layout                 domain.LindormLayout
	queryTimeout           time.Duration
}

func (c Elasticsearch) legacy(k domain.Index) (elasticIndex, error) {
	if k.Backend != "elasticsearch" && k.Backend != "elasticsearch-ja" && k.Backend != "huawei_cloud" && k.Backend != "lindorm" || !collectionName.MatchString(k.Collection) || k.Collection[0] == '_' || k.Dataset == "" || k.Tenant == "" {
		return elasticIndex{}, domain.ErrVectorRoute
	}
	if k.Backend == "huawei_cloud" {
		h, err := c.huaweiClient()
		return elasticIndex{elasticClient: h, name: strings.ToLower(k.Collection), dataset: k.Dataset}, err
	}
	if k.Backend == "lindorm" {
		if !k.Lindorm.Valid() {
			return elasticIndex{}, domain.ErrVectorRoute
		}
		h, e := c.client()
		idx := elasticIndex{elasticClient: h, name: strings.ToLower(k.Collection), dataset: k.Dataset, layout: k.Lindorm, queryTimeout: c.LindormTimeout}
		if idx.layout.Shared {
			if idx.layout.Dimension <= 0 {
				return elasticIndex{}, domain.ErrVectorRoute
			}
			idx.routing = idx.name
			idx.name = "ugc_index_" + strconv.Itoa(idx.layout.Dimension) + "_" + idx.layout.Method + "_" + idx.layout.Distance
		}
		return idx, e
	}
	if c.HuaweiHosts != "" {
		return elasticIndex{}, domain.ErrVectorRoute
	}
	h, err := c.client()
	return elasticIndex{elasticClient: h, name: strings.ToLower(k.Collection), dataset: k.Dataset}, err
}

// CSS accepts multiple nodes from one cluster. Retry only configured
// peers with the same protocol and path, preserving TLS verification.
func (c Elasticsearch) huaweiClient() (elasticClient, error) {
	if c.HuaweiHosts == "" || (c.User == "") != (c.Password == "") {
		return elasticClient{}, domain.ErrVectorRoute
	}
	var hosts []string
	var first *url.URL
	for _, host := range strings.Split(c.HuaweiHosts, ",") {
		u, err := url.Parse(strings.TrimSpace(host))
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return elasticClient{}, domain.ErrVectorRoute
		}
		u.Path = strings.TrimRight(u.Path, "/")
		if first == nil {
			first = u
		} else if u.Scheme != first.Scheme || u.Path != first.Path {
			return elasticClient{}, domain.ErrVectorRoute
		}
		hosts = append(hosts, u.Host)
	}
	ep := domain.VectorEndpoint{URL: first.String()}
	if c.User != "" {
		ep.Key = "Basic " + base64.StdEncoding.EncodeToString([]byte(c.User+":"+c.Password))
	}
	h, err := newVectorHTTP(ep, "Authorization", 60*time.Second)
	if err != nil {
		return elasticClient{}, err
	}
	if err = h.configureTLS(c.CA, ""); err != nil {
		return elasticClient{}, err
	}
	h.retryHosts = hosts
	h.retries = min(10, max(2, len(hosts)-1))
	h.retryTimeout = true
	return elasticClient{h}, nil
}

func legacyElasticMapping(backend string, dim int) fields {
	content := fields{"type": "text"}
	props := fields{
		"page_content": content,
		"vector":       fields{"type": "dense_vector", "index": true, "dims": dim, "similarity": "cosine"},
		"metadata":     fields{"type": "object", "properties": fields{"doc_id": fields{"type": "keyword"}, "document_id": fields{"type": "keyword"}}},
	}
	doc := fields{"mappings": fields{"properties": props}}
	if backend == "opensearch" {
		doc["settings"] = fields{"index": fields{"knn": true}}
		props["vector"] = fields{"type": "knn_vector", "dimension": dim, "method": fields{
			"name": "hnsw", "space_type": "l2", "engine": "faiss", "parameters": fields{"ef_construction": 64, "m": 8},
		}}
	}
	if backend == "huawei_cloud" {
		doc["settings"] = fields{"index.vector": true}
		props["vector"] = fields{"type": "vector", "dimension": dim, "indexing": true, "algorithm": "GRAPH", "metric": "cosine", "neighbors": 32, "efc": 128}
	}
	if backend == "elasticsearch-ja" {
		content["analyzer"], content["search_analyzer"] = "ja_analyzer", "ja_analyzer"
		doc["settings"] = fields{"analysis": fields{"analyzer": fields{"ja_analyzer": fields{
			"type": "custom", "tokenizer": "kuromoji_tokenizer", "char_filter": []string{"icu_normalizer", "kuromoji_iteration_mark"},
			"filter": []string{"kuromoji_baseform", "kuromoji_part_of_speech", "ja_stop", "kuromoji_number", "kuromoji_stemmer"},
		}}}}
	}
	return doc
}

func (c elasticIndex) mapping(backend string, dim int) fields {
	if backend != "lindorm" {
		return legacyElasticMapping(backend, dim)
	}
	return fields{
		"settings": fields{"index": fields{"knn": true, "knn_routing": c.layout.Shared}},
		"mappings": fields{"properties": fields{
			"page_content": fields{"type": "text"},
			"vector":       fields{"type": "knn_vector", "dimension": dim, "method": fields{"name": c.layout.Method, "space_type": c.layout.Distance, "engine": "lvector"}},
		}},
	}
}
func (c elasticIndex) ensure(ctx context.Context, backend string, dim int) error {
	var all map[string]elasticMapping
	path := "/" + c.name
	err := c.request(ctx, "GET", path+"/_mapping", nil, &all)
	if errors.Is(err, errNoCollection) {
		// Creation may race another ingester. Re-read the actual mapping before writing.
		var result struct{ Acknowledged bool }
		err = c.request(ctx, "PUT", path, c.mapping(backend, dim), &result)
		if err == nil && result.Acknowledged {
			return nil
		}
		err = c.request(ctx, "GET", path+"/_mapping", nil, &all)
	}
	if err != nil {
		return domain.ErrVectorStore
	}
	m := all[c.name].Mappings
	props := m.Properties
	v := props["vector"]
	if len(all) != 1 || m.Source.Enabled != nil && !*m.Source.Enabled || props["page_content"].Type != "text" {
		return domain.ErrVectorRoute
	}
	if backend == "opensearch" || backend == "lindorm" {
		if backend == "lindorm" && (v.Method.Engine != "lvector" || v.Method.Name != c.layout.Method || v.Method.Space != c.layout.Distance) {
			return domain.ErrVectorRoute
		}
		if v.Type != "knn_vector" {
			return domain.ErrVectorRoute
		}
		if v.Dimension != dim {
			return domain.ErrEmbedding
		}
		return nil
	}
	if backend == "huawei_cloud" {
		if v.Type != "vector" || v.Indexing != nil && !*v.Indexing || !strings.EqualFold(v.Metric, "cosine") {
			return domain.ErrVectorRoute
		}
		if v.Dimension != dim {
			return domain.ErrEmbedding
		}
		return nil
	}
	if v.Type != "dense_vector" || !v.Index || v.Similarity != "cosine" || v.Element != "" && v.Element != "float" {
		return domain.ErrVectorRoute
	}
	if v.Dims != dim {
		return domain.ErrEmbedding
	}
	return nil
}

type elasticHits struct {
	TimedOut bool                 `json:"timed_out"`
	Shards   struct{ Failed int } `json:"_shards"`
	Hits     struct {
		Hits  []elasticHit
		Total *struct {
			Value    int
			Relation string
		}
	}
}

func (c elasticIndex) hits(ctx context.Context, req fields) ([]elasticHit, error) {
	r, err := c.searchPage(ctx, req)
	if errors.Is(err, errNoCollection) {
		return nil, nil
	}
	return r.Hits.Hits, err
}

func (c elasticIndex) searchPage(ctx context.Context, req fields) (elasticHits, error) {
	var r elasticHits
	path := "/" + c.name + "/_search"
	params := url.Values{}
	if c.routing != "" {
		params.Set("routing", c.routing)
	}
	if c.queryTimeout > 0 {
		params.Set("timeout", strconv.FormatInt(max(1, c.queryTimeout.Milliseconds()), 10)+"ms")
	}
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	if err := c.request(ctx, "POST", path, req, &r); err != nil {
		return r, err
	}
	if r.TimedOut || r.Shards.Failed != 0 || r.Hits.Hits == nil {
		return r, domain.ErrVectorStore
	}
	return r, nil
}

type elasticHit struct {
	Index  string  `json:"_index"`
	Seq    *int64  `json:"_seq_no"`
	Term   int64   `json:"_primary_term"`
	ID     string  `json:"_id"`
	Score  float64 `json:"_score"`
	Source struct {
		Metadata domain.VectorMetadata `json:"metadata"`
		Routing  string                `json:"routing_field"`
		Content  string                `json:"page_content"`
		Vector   []float64             `json:"vector"`
	} `json:"_source"`
}

// Dify 1.21.1 left dataset_id dynamically mapped, normally as text with
// a keyword subfield. Also support deployments with an explicit keyword.
func (c elasticIndex) filter(documents []string) []fields {
	owner := fields{"bool": fields{"minimum_should_match": 1, "should": []fields{
		{"term": fields{"metadata.dataset_id.keyword": c.dataset}}, {"term": fields{"metadata.dataset_id": c.dataset}},
	}}}
	filter := []fields{owner}
	if len(documents) > 0 {
		key := "metadata.document_id"
		if c.layout.Method != "" {
			key += ".keyword"
		}
		filter = append(filter, fields{"terms": fields{key: documents}})
	}
	if c.routing != "" {
		filter = append(filter, fields{"term": fields{"routing_field.keyword": c.routing}})
	}
	return filter
}

func (v Elasticsearch) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if k.Backend == "lindorm" && !k.Pinned && k.Lindorm.Dimension == 0 {
		return nil, nil
	}
	c, err := v.legacy(k)
	if err != nil {
		return nil, err
	}
	return c.searchPoints(ctx, q, k.Backend)
}

func (c elasticIndex) searchPoints(ctx context.Context, q domain.VectorQuery, backend string) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 || len(q.Vector) == 0 && q.Text == "" {
		return nil, nil
	}
	openSearch := backend == "opensearch"
	req := fields{"size": q.Limit}
	filters := c.filter(q.Documents)
	if backend == "huawei_cloud" && len(q.Documents) > 0 {
		// Originally only doc_id was explicit in the CSS mapping.
		filters[1] = fields{"bool": fields{"minimum_should_match": 1, "should": []fields{
			{"terms": fields{"metadata.document_id.keyword": q.Documents}}, filters[1],
		}}}
	}
	if len(q.Vector) > 0 && backend == "lindorm" {
		if c.layout.Dimension > 0 && len(q.Vector) != c.layout.Dimension {
			return nil, domain.ErrEmbedding
		}
		req["query"] = fields{"knn": fields{"vector": fields{"vector": q.Vector, "k": q.Limit, "filter": fields{"bool": fields{"must": filters}}}}}
		req["ext"] = fields{"lvector": fields{"filter_type": "pre_filter"}}
	} else if len(q.Vector) > 0 && backend == "huawei_cloud" {
		req["query"] = fields{"vector": fields{"vector": fields{"vector": q.Vector, "topk": q.Limit, "filter": fields{"bool": fields{"filter": filters}}}}}
	} else if len(q.Vector) > 0 && openSearch {
		if len(q.Documents) > 0 {
			req["query"] = fields{"script_score": fields{"query": fields{"bool": fields{"filter": filters}}, "script": fields{"source": "knn_score", "lang": "knn", "params": fields{"field": "vector", "query_value": q.Vector, "space_type": "l2"}}}}
		} else {
			req["query"] = fields{"knn": fields{"vector": fields{"vector": q.Vector, "k": q.Limit, "filter": fields{"bool": fields{"filter": filters}}}}}
		}
	} else if len(q.Vector) > 0 {
		req["knn"] = fields{"field": "vector", "query_vector": q.Vector, "k": q.Limit, "num_candidates": (3*q.Limit + 1) / 2, "filter": filters}
	} else {
		req["query"] = fields{"bool": fields{"must": fields{"match": fields{"page_content": q.Text}}, "filter": filters}}
	}
	hits, err := c.hits(ctx, req)
	if err != nil {
		return nil, err
	}
	var out []domain.Point
	for _, hit := range hits {
		p := hit.Source
		if c.routing != "" && p.Routing != c.routing || p.Metadata.Dataset != c.dataset || p.Metadata.Node == "" || !openSearch && p.Metadata.Node != hit.ID || p.Metadata.Document == "" || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Metadata.Document) {
			continue
		}
		score := 0.0
		if len(q.Vector) > 0 {
			score = hit.Score
			if score < q.Threshold {
				continue
			}
		}
		out = append(out, domain.Point{VectorMetadata: p.Metadata, Score: score, Vector: p.Vector, Content: p.Content})
	}
	return out, nil
}

type elasticState struct {
	elasticHit
	Found *bool                  `json:"found"`
	Error *struct{ Type string } `json:"error"`
}

func (c elasticIndex) states(ctx context.Context, ids []string) ([]elasticState, error) {
	var reply struct{ Docs []elasticState }
	path := "/" + c.name + "/_mget?_source_includes=metadata"
	if c.routing != "" {
		path += ",routing_field&routing=" + url.QueryEscape(c.routing)
	}
	err := c.request(ctx, "POST", path, fields{"ids": ids}, &reply)
	if err != nil {
		return nil, err
	}
	if len(reply.Docs) != len(ids) {
		return nil, domain.ErrVectorStore
	}
	missing := 0
	for i, s := range reply.Docs {
		if s.Index != c.name || s.ID != ids[i] {
			return nil, domain.ErrVectorStore
		}
		if s.Error != nil && s.Error.Type == "index_not_found_exception" && s.Found == nil {
			missing++
			continue
		}
		if s.Found == nil || s.Error != nil {
			return nil, domain.ErrVectorStore
		}
		if *s.Found && (s.Seq == nil || *s.Seq < 0 || s.Term <= 0) {
			return nil, domain.ErrVectorStore
		}
	}
	if missing == len(ids) {
		return nil, errNoCollection
	}
	if missing != 0 {
		return nil, domain.ErrVectorStore
	}
	return reply.Docs, nil
}

// A concurrent writer can change ownership after _mget. Never overwrite or
// delete an unrelated point, even when an old collection name is reused.
func (c elasticIndex) write(ctx context.Context, ids []string, points []domain.Point) error {
	current, err := c.states(ctx, ids)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	expected := make([]elasticOp, 0, len(ids))
	for i, state := range current {
		meta := fields{"_index": c.name, "_id": state.ID}
		if c.routing != "" {
			meta["routing"] = c.routing
		}
		op := "create"
		if *state.Found {
			m := state.Source.Metadata
			if c.routing != "" && state.Source.Routing != c.routing || m.Dataset != c.dataset || m.Node != state.ID {
				if points == nil {
					continue
				}
				return domain.ErrVectorRoute
			}
			meta["if_seq_no"], meta["if_primary_term"] = *state.Seq, state.Term
			op = "index"
			if points == nil {
				op = "delete"
			}
		} else if points == nil {
			continue
		}
		if enc.Encode(fields{op: meta}) != nil {
			return domain.ErrVectorStore
		}
		if points != nil {
			p := points[i]
			record := fields{"page_content": p.Content, "vector": p.Vector, "metadata": p.VectorMetadata}
			if c.routing != "" {
				record["routing_field"] = c.routing
			}
			if enc.Encode(record) != nil {
				return domain.ErrEmbedding
			}
		}
		expected = append(expected, elasticOp{op, state.ID})
	}
	if len(expected) == 0 {
		return nil
	}
	return c.writeBatch(ctx, expected, body.Bytes())
}

func (v Elasticsearch) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	c, err := v.legacy(k)
	if err != nil {
		return err
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	if c.layout.Dimension > 0 && c.layout.Dimension != len(points[0].Vector) {
		return domain.ErrEmbedding
	}
	if err = c.ensure(ctx, k.Backend, len(points[0].Vector)); err != nil {
		return err
	}
	for start := 0; start < len(points); start += 128 {
		end := min(len(points), start+128)
		if err = c.write(ctx, ids[start:end], points[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (v Elasticsearch) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 || k.Backend == "lindorm" && !k.Pinned && k.Lindorm.Dimension == 0 {
		return nil
	}
	c, err := v.legacy(k)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(ids, 256) {
		err = c.write(ctx, batch, nil)
		if errors.Is(err, errNoCollection) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (v Elasticsearch) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

// The release keys points by doc_id. Page in that order, and defer deletion
// until every expected ID has been observed in the correct dataset.
func (v Elasticsearch) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	c, err := v.legacy(k)
	if err != nil {
		return err
	}
	expected := make(map[string]bool, len(nodes))
	for _, id := range nodes {
		if id == "" || expected[id] {
			return domain.ErrVectorStore
		}
		expected[id] = true
	}
	const size = 256
	req := fields{"size": size, "_source": []string{"metadata"}, "sort": []string{"metadata.doc_id"}, "query": fields{"bool": fields{"filter": c.filter(nil)}}}
	if k.Backend == "lindorm" {
		req["sort"] = []string{"metadata.doc_id.keyword"}
		req["_source"] = []string{"metadata", "routing_field"}
	}
	var stale []string
	after := ""
	for {
		hits, err := c.hits(ctx, req)
		if err != nil {
			return err
		}
		for _, hit := range hits {
			m := hit.Source.Metadata
			if c.routing != "" && hit.Source.Routing != c.routing || hit.ID <= after || m.Dataset != k.Dataset || m.Node != hit.ID {
				return domain.ErrVectorStore
			}
			after = hit.ID
			if expected[hit.ID] {
				delete(expected, hit.ID)
			} else {
				stale = append(stale, hit.ID)
			}
		}
		if len(hits) < size {
			break
		}
		req["search_after"] = []string{after}
	}
	if len(expected) != 0 {
		return domain.ErrVectorStore
	}
	return v.Delete(ctx, k, stale)
}
