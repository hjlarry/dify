package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Qdrant struct {
	Endpoint      domain.VectorEndpoint
	TenantBinding func(context.Context, string, bool) (domain.VectorEndpoint, error)
	Timeout       time.Duration
	Replication   int
}

type qdrantCollection struct {
	vectorHTTP
	base, dataset string
	tidb          bool
}
type fields = domain.Object

func (v Qdrant) open(ctx context.Context, k domain.Index, allocate bool) (qdrantCollection, error) {
	var c qdrantCollection
	if !collectionName.MatchString(k.Collection) || k.Tenant == "" || k.Dataset == "" {
		return c, domain.ErrVectorRoute
	}
	endpoint := v.Endpoint
	switch k.Backend {
	case "qdrant":
	case "tidb_on_qdrant":
		if v.TenantBinding == nil {
			return c, domain.ErrVectorRoute
		}
		binding, err := v.TenantBinding(ctx, k.Tenant, allocate)
		if errors.Is(err, domain.ErrVectorPending) {
			return c, domain.ErrVectorPending
		}
		if err != nil || binding.Key == "" {
			return c, domain.ErrVectorRoute
		}
		if binding.URL != "" {
			endpoint.URL = binding.URL
		}
		endpoint.Key = binding.Key
		c.tidb = true
	default:
		return c, domain.ErrVectorRoute
	}
	h, err := newVectorHTTP(endpoint, "api-key", v.Timeout)
	c.vectorHTTP, c.base, c.dataset = h, "/collections/"+k.Collection, k.Dataset
	return c, err
}

func (c qdrantCollection) call(ctx context.Context, method, path string, body, out any) error {
	var response struct {
		Status string          `json:"status"`
		Result json.RawMessage `json:"result"`
	}
	err := c.request(ctx, method, c.base+path, body, &response)
	if err != nil {
		return err
	}
	if response.Status != "ok" || len(response.Result) == 0 || string(response.Result) == "null" || string(response.Result) == "false" {
		return domain.ErrVectorStore
	}
	if out != nil {
		if json.Unmarshal(response.Result, out) != nil {
			return domain.ErrVectorStore
		}
	} else if response.Result[0] == '{' {
		var r struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(response.Result, &r) != nil || r.Status != "completed" {
			return domain.ErrVectorStore
		}
	}
	return nil
}

func (c qdrantCollection) ensure(ctx context.Context, dim, replicas int) error {
	var info struct {
		Config struct {
			Params struct {
				Vectors struct {
					Size int `json:"size"`
				} `json:"vectors"`
			} `json:"params"`
		} `json:"config"`
		Schema map[string]json.RawMessage `json:"payload_schema"`
	}
	err := c.call(ctx, "GET", "", nil, &info)
	if errors.Is(err, errNoCollection) {
		req := fields{"vectors": fields{"size": dim, "distance": "Cosine"}, "replication_factor": max(1, replicas),
			"hnsw_config": fields{"m": 0, "payload_m": 16, "ef_construct": 100, "full_scan_threshold": 10000, "max_indexing_threads": 0, "on_disk": false}}
		if !c.tidb {
			req["write_consistency_factor"] = 1
		}
		err = c.call(ctx, "PUT", "", req, nil)
		if errors.Is(err, errCollectionExists) {
			err = c.call(ctx, "GET", "", nil, &info)
		}
	}
	if err != nil {
		return err
	}
	if n := info.Config.Params.Vectors.Size; n != 0 && n != dim {
		return domain.ErrEmbedding
	}
	for _, key := range []string{"group_id", "metadata.doc_id", "metadata.document_id", "page_content"} {
		if info.Schema[key] != nil {
			continue
		}
		var schema any = "keyword"
		if key == "page_content" {
			schema = fields{"type": "text", "tokenizer": "multilingual", "min_token_len": 2, "max_token_len": 20, "lowercase": true}
		}
		err = c.call(ctx, "PUT", "/index?wait=true", fields{"field_name": key, "field_schema": schema}, nil)
		if err != nil && !errors.Is(err, errCollectionExists) {
			return err
		}
	}
	return nil
}

func (c qdrantCollection) must() []fields {
	if c.tidb {
		return []fields{}
	}
	return []fields{{"key": "group_id", "match": fields{"value": c.dataset}}}
}
func (c qdrantCollection) remove(ctx context.Context, condition fields) error {
	req := fields{"filter": fields{"must": append(c.must(), condition)}}
	err := c.call(ctx, "POST", "/points/delete?wait=true", req, nil)
	if errors.Is(err, errNoCollection) {
		return nil
	}
	return err
}

func (v Qdrant) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(ctx, k, false)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(ids, 1000) {
		if err = c.remove(ctx, fields{"key": "metadata.doc_id", "match": fields{"any": batch}}); err != nil {
			return err
		}
	}
	return nil
}

type qPayload struct {
	Content  string                `json:"page_content"`
	Metadata domain.VectorMetadata `json:"metadata"`
	Dataset  string                `json:"group_id"`
}

func qdrantPointID(dataset, node string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify:qdrant:"+dataset+":"+node)).String()
}

func (v Qdrant) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.upsert(ctx, k, points, true)
}

func (v Qdrant) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.upsert(ctx, k, points, false)
}

func (v Qdrant) upsert(ctx context.Context, k domain.Index, points []domain.Point, removeAliases bool) error {
	if len(points) == 0 {
		return nil
	}
	c, err := v.open(ctx, k, true)
	if err != nil {
		return err
	}
	dim := len(points[0].Vector)
	for _, p := range points {
		if p.Node == "" || p.Dataset != k.Dataset || p.Document == "" || len(p.Vector) != dim || dim == 0 {
			return domain.ErrEmbedding
		}
	}
	if err = c.ensure(ctx, dim, v.Replication); err != nil {
		return err
	}
	for batch := range slices.Chunk(points, 64) {
		items := make([]fields, len(batch))
		var legacy []string
		for i, p := range batch {
			id := p.Node
			if !c.tidb {
				id = qdrantPointID(k.Dataset, p.Node)
				if parsed, e := uuid.Parse(p.Node); removeAliases && e == nil {
					legacy = append(legacy, parsed.String())
				}
			}
			items[i] = fields{"id": id, "vector": p.Vector, "payload": qPayload{p.Content, p.VectorMetadata, k.Dataset}}
		}
		if err = c.call(ctx, "PUT", "/points?wait=true", fields{"points": items}, nil); err != nil {
			return err
		}
		if len(legacy) > 0 {
			if err = c.remove(ctx, fields{"has_id": legacy}); err != nil {
				return err
			}
		}
	}
	return nil
}

type qResult struct {
	Vector  []float64 `json:"vector"`
	Payload qPayload  `json:"payload"`
	Score   float64   `json:"score"`
}

func (v Qdrant) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 {
		return nil, nil
	}
	c, err := v.open(ctx, k, false)
	if err != nil {
		return nil, err
	}
	must := c.must()
	if len(q.Documents) > 0 {
		must = append(must, fields{"key": "metadata.document_id", "match": fields{"any": q.Documents}})
	}
	var results []qResult
	if len(q.Vector) > 0 {
		if !c.tidb && q.Threshold >= 1 {
			return nil, nil
		}
		req := fields{"vector": q.Vector, "limit": q.Limit, "with_payload": true, "with_vector": false, "score_threshold": q.Threshold}
		if len(must) > 0 {
			req["filter"] = fields{"must": must}
		}
		if err = c.call(ctx, "POST", "/points/search", req, &results); err != nil {
			return nil, err
		}
	} else {
		results, err = c.fullText(ctx, q, must)
		if err != nil {
			return nil, err
		}
	}
	out := make([]domain.Point, 0, len(results))
	seen := map[string]bool{}
	for _, r := range results {
		p := r.Payload
		m := p.Metadata
		if p.Dataset != k.Dataset && (!c.tidb || p.Dataset != "") || m.Dataset != "" && m.Dataset != k.Dataset || m.Node == "" || seen[m.Node] {
			continue
		}
		if len(q.Vector) > 0 && r.Score < q.Threshold {
			continue
		}
		if len(q.Documents) > 0 && !slices.Contains(q.Documents, m.Document) {
			continue
		}
		m.Dataset = k.Dataset
		seen[m.Node] = true
		out = append(out, domain.Point{VectorMetadata: m, Content: p.Content, Vector: r.Vector, Score: r.Score})
		if len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

func (c qdrantCollection) fullText(ctx context.Context, q domain.VectorQuery, must []fields) ([]qResult, error) {
	var groups [][]qResult
	words := map[string]bool{}
	for _, word := range strings.Fields(q.Text) {
		if words[word] {
			continue
		}
		words[word] = true
		filter := fields{"must": append(must, fields{"key": "page_content", "match": fields{"text": word}})}
		req := fields{"filter": filter, "limit": q.Limit, "with_payload": true, "with_vector": true}
		var res struct {
			Points []qResult `json:"points"`
		}
		if err := c.call(ctx, "POST", "/points/scroll", req, &res); err != nil {
			return nil, err
		}
		groups = append(groups, res.Points)
		if len(groups) == 10 {
			break
		}
	}
	// Dify treats the words as OR. Give each word one unseen match per round.
	seen := map[string]bool{}
	var out []qResult
	for {
		before := len(out)
		for i := range groups {
			for len(groups[i]) > 0 {
				r := groups[i][0]
				groups[i] = groups[i][1:]
				id := r.Payload.Metadata.Node
				if seen[id] {
					continue
				}
				seen[id] = true
				out = append(out, r)
				break
			}
		}
		if len(out) == before || len(out) >= q.Limit {
			return out, nil
		}
	}
}

// AddKeywordIndex operates on a bound collection without provisioning it.
// A removed collection is a normal outcome for historical bindings.
func (v Qdrant) AddKeywordIndex(ctx context.Context, collection, field string) (bool, error) {
	if !collectionName.MatchString(collection) || strings.TrimSpace(field) == "" {
		return false, domain.ErrVectorRoute
	}
	h, err := newVectorHTTP(v.Endpoint, "api-key", v.Timeout)
	if err != nil {
		return false, err
	}
	c := qdrantCollection{vectorHTTP: h, base: "/collections/" + collection}
	err = c.call(ctx, "PUT", "/index?wait=true", fields{"field_name": field, "field_schema": "keyword"}, nil)
	if errors.Is(err, errNoCollection) {
		return false, nil
	}
	return err == nil, err
}
