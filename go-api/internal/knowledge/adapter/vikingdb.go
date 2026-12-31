package adapter

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/volcengine/volc-sdk-golang/base"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type VikingDB struct {
	Host, Scheme, Region          string
	AccessKey, Secret             string `json:"-"`
	ConnectTimeout, SocketTimeout time.Duration
}

type vikingIndex struct {
	client                              http.Client
	credentials                         base.Credentials
	endpoint, collection, name, dataset string
}

func (v VikingDB) open(k domain.Index) (*vikingIndex, error) {
	if v.Host == "" || strings.ContainsAny(v.Host, "@/?#") || v.Region == "" || v.AccessKey == "" || v.Secret == "" || k.Dataset == "" || !collectionName.MatchString(k.Collection) {
		return nil, domain.ErrVectorRoute
	}
	transport, err := newVectorHTTP(domain.VectorEndpoint{URL: v.Scheme + "://" + v.Host}, "", v.SocketTimeout)
	if err != nil {
		return nil, err
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: v.ConnectTimeout, KeepAlive: 30 * time.Second}).DialContext
	tr.ResponseHeaderTimeout = v.SocketTimeout
	transport.client.Timeout = v.SocketTimeout + v.ConnectTimeout
	transport.client.Transport = tr
	name := strings.ToLower(k.Collection)
	return &vikingIndex{client: transport.client, credentials: base.Credentials{AccessKeyID: v.AccessKey, SecretAccessKey: v.Secret, Region: v.Region, Service: "air"}, endpoint: transport.endpoint + "/api/", collection: name, name: name + "_idx", dataset: k.Dataset}, nil
}

// The v1 API signs metadata query parameters and also signs a JSON body
// for GET /collection/fetch_data. Preserve that body through the transport.
func (c *vikingIndex) call(ctx context.Context, path string, body fields, out any) error {
	method := http.MethodPost
	route := c.endpoint + path
	if body == nil {
		method = http.MethodGet
		query := url.Values{"collection_name": {c.collection}}
		if path == "index/info" {
			query.Set("index_name", c.name)
		}
		route += "?" + query.Encode()
	} else {
		if path == "collection/fetch_data" {
			method = http.MethodGet
		}
		body["collection_name"] = c.collection
		if strings.HasPrefix(path, "index/") {
			body["index_name"] = c.name
		}
	}
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return domain.ErrVectorStore
		}
	}
	r, err := http.NewRequestWithContext(ctx, method, route, bytes.NewReader(payload))
	if err != nil {
		return domain.ErrVectorRoute
	}
	r.Header.Set("Content-Type", "application/json")
	c.credentials.Sign(r)
	resp, err := c.client.Do(r)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var envelope struct {
		Code *int
		Data json.RawMessage
	}
	const limit = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &envelope) != nil || envelope.Code == nil {
		return vectorDBError(ctx, domain.ErrVectorStore)
	}
	if resp.StatusCode == 400 || resp.StatusCode == 404 {
		if path == "collection/info" && *envelope.Code == 1000005 || path == "index/info" && *envelope.Code == 1000008 {
			return errNoCollection
		}
	}
	if resp.StatusCode != 200 || *envelope.Code != 0 {
		return domain.ErrVectorStore
	}
	if out != nil && (bytes.Equal(envelope.Data, []byte("null")) || json.Unmarshal(envelope.Data, out) != nil) {
		return domain.ErrVectorStore
	}
	return nil
}

func (c *vikingIndex) dimension(ctx context.Context) (int, error) {
	var spec struct {
		Primary string `json:"primary_key"`
		Fields  []struct {
			Name string `json:"field_name"`
			Type string `json:"field_type"`
			Dim  int
		}
	}
	if err := c.call(ctx, "collection/info", nil, &spec); err != nil {
		return 0, err
	}
	if spec.Primary == "id" {
		for _, f := range spec.Fields {
			if f.Name == "vector" && f.Type == "vector" && f.Dim > 0 {
				return f.Dim, nil
			}
		}
	}
	return 0, domain.ErrVectorStore
}

func (c *vikingIndex) ensure(ctx context.Context, dim int) error {
	actual, err := c.dimension(ctx)
	switch {
	case errors.Is(err, errNoCollection):
		spec := fields{"description": "Collection For Dify", "primary_key": "id", "fields": []fields{
			{"field_name": "id", "field_type": "string"}, {"field_name": "metadata", "field_type": "string"}, {"field_name": "group_id", "field_type": "string"},
			{"field_name": "page_content", "field_type": "text"}, {"field_name": "vector", "field_type": "vector", "dim": dim},
		}}
		if err = c.call(ctx, "collection/create", spec, nil); err != nil {
			return err
		}
	case err != nil:
		return err
	case actual != dim:
		return domain.ErrVectorStore
	}
	var info struct {
		Partition string `json:"partition_by"`
	}
	if err = c.call(ctx, "index/info", nil, &info); errors.Is(err, errNoCollection) {
		return c.call(ctx, "index/create", fields{"cpu_quota": 2, "partition_by": "group_id", "description": "Index For Dify",
			"vector_index": fields{"distance": "l2", "index_type": "hnsw", "quant": "float", "hnsw_m": 20, "hnsw_cef": 400, "hnsw_sef": 800}}, nil)
	}
	if err != nil {
		return err
	}
	if info.Partition != "group_id" {
		return domain.ErrVectorStore
	}
	return nil
}

type vikingRow struct {
	ID       string    `json:"id"`
	Group    string    `json:"group_id"`
	Content  string    `json:"page_content"`
	Metadata string    `json:"metadata"`
	Vector   []float64 `json:"vector,omitempty"`
	Message  string    `json:"message,omitempty"`
}

func (r vikingRow) point(id string) (domain.Point, error) {
	p := domain.Point{Content: r.Content}
	if id == "" || r.ID != "" && r.ID != id || r.Group == "" || json.Unmarshal([]byte(r.Metadata), &p.VectorMetadata) != nil || p.Node != id || p.Dataset != r.Group || p.Document == "" {
		return domain.Point{}, domain.ErrVectorStore
	}
	return p, nil
}

// A missing key is an explicit item in a successful batch response.
// Truncated responses cannot be treated as proof that a key is free.
func (c *vikingIndex) owned(ctx context.Context, ids []string) ([]string, error) {
	found := make([]string, 0, len(ids))
	for batch := range slices.Chunk(ids, 100) {
		expected := map[string]bool{}
		for _, id := range batch {
			if id == "" || expected[id] {
				return nil, domain.ErrVectorStore
			}
			expected[id] = true
		}
		var rows []vikingRow
		if err := c.call(ctx, "collection/fetch_data", fields{"primary_keys": batch}, &rows); err != nil {
			return nil, err
		}
		if len(rows) != len(batch) {
			return nil, domain.ErrVectorStore
		}
		for _, r := range rows {
			if !expected[r.ID] {
				return nil, domain.ErrVectorStore
			}
			delete(expected, r.ID)
			if r.Metadata == "" && r.Group == "" && (r.Message == "no data found" || r.Message == "data does not exist") {
				continue
			}
			if _, err := r.point(r.ID); err != nil || r.Group != c.dataset {
				return nil, domain.ErrVectorStore
			}
			found = append(found, r.ID)
		}
	}
	return found, nil
}

func (v VikingDB) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	defer c.client.CloseIdleConnections()
	if err = c.ensure(ctx, len(points[0].Vector)); err != nil {
		return err
	}
	if _, err = c.owned(ctx, ids); err != nil {
		return err
	}
	for batch := range slices.Chunk(points, 100) {
		rows := make([]vikingRow, 0, len(batch))
		for _, p := range batch {
			meta, _ := json.Marshal(p.VectorMetadata)
			rows = append(rows, vikingRow{ID: p.Node, Group: k.Dataset, Content: p.Content, Metadata: string(meta), Vector: p.Vector})
		}
		if err = c.call(ctx, "collection/upsert_data", fields{"fields": rows, "ttl": nil}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (v VikingDB) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (c *vikingIndex) remove(ctx context.Context, ids []string) error {
	owned, err := c.owned(ctx, ids)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(owned, 100) {
		if err = c.call(ctx, "collection/del_data", fields{"primary_keys": batch}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (v VikingDB) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	defer c.client.CloseIdleConnections()
	if _, err = c.dimension(ctx); errors.Is(err, errNoCollection) {
		return nil
	} else if err != nil {
		return err
	}
	return c.remove(ctx, ids)
}

type vikingHit struct {
	ID     string
	Fields vikingRow
	Score  *float64
}

func (c *vikingIndex) hits(ctx context.Context, limit int, vector []float64, exclude []string) ([]vikingHit, error) {
	search := fields{"partition": "default", "limit": limit, "output_fields": []string{"group_id", "metadata", "page_content"}}
	if len(vector) > 0 {
		search["order_by_vector"] = fields{"vectors": [][]float64{vector}}
	} else {
		search["filter"] = fields{"op": "must", "field": "group_id", "conds": []string{c.dataset}}
		search["output_fields"] = []string{"group_id", "metadata"}
	}
	if len(exclude) > 0 {
		search["primary_key_not_in"] = exclude
	}
	var result [][]vikingHit
	if err := c.call(ctx, "index/search", fields{"search": search}, &result); err != nil {
		return nil, err
	}
	if len(result) != 1 || result[0] == nil || len(result[0]) > limit {
		return nil, domain.ErrVectorStore
	}
	return result[0], nil
}

func (v VikingDB) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if len(q.Vector) == 0 {
		return nil, nil
	}
	c, err := v.open(k)
	if err != nil {
		return nil, err
	}
	defer c.client.CloseIdleConnections()

	if q.Limit <= 0 {
		return nil, domain.ErrVectorStore
	}
	// Document IDs live in a serialized JSON string. Continue past candidates
	// filtered out locally instead of applying top-k to unrelated documents.
	var out []domain.Point
	var exclude []string
	seen := map[string]bool{}
	limit := q.Limit
	for len(out) < q.Limit {
		hits, err := c.hits(ctx, limit, q.Vector, exclude)
		if err != nil {
			return nil, err
		}
		above := false
		for _, hit := range hits {
			p, err := hit.Fields.point(hit.ID)
			if err != nil || hit.Score == nil || seen[hit.ID] {
				return nil, domain.ErrVectorStore
			}
			seen[hit.ID] = true
			exclude = append(exclude, hit.ID)
			if *hit.Score < q.Threshold {
				continue
			}
			above = true
			if p.Dataset != k.Dataset || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
				continue
			}
			p.Score = *hit.Score
			out = append(out, p)
		}
		if len(hits) < limit || !above {
			break
		}
		limit = max(64, limit)
	}
	slices.SortStableFunc(out, func(a, b domain.Point) int { return cmp.Compare(b.Score, a.Score) })
	return out[:min(len(out), q.Limit)], nil
}

func (v VikingDB) VerifyAndPrune(ctx context.Context, k domain.Index, ids []string) error {
	inv, err := newVectorInventory(ids)
	if err != nil {
		return err
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	defer c.client.CloseIdleConnections()
	if _, err = c.dimension(ctx); err != nil {
		if len(ids) == 0 && errors.Is(err, errNoCollection) {
			return nil
		}
		return err
	}
	found, err := c.owned(ctx, ids)
	if err != nil {
		return err
	}
	if len(found) != len(ids) {
		return domain.ErrVectorStore
	}
	// Unordered v1 index searches do not provide a stable cursor. Exclude
	// already observed keys, and reject a repeated page or an indexing gap.
	var seen []string
	for {
		hits, err := c.hits(ctx, 256, nil, seen)
		if err != nil {
			return err
		}
		if len(hits) == 0 {
			break
		}
		for _, hit := range hits {
			p, err := hit.Fields.point(hit.ID)
			if err != nil || p.Dataset != k.Dataset {
				return domain.ErrVectorStore
			}
			if err = inv.observe(p.Node); err != nil {
				return err
			}
			seen = append(seen, p.Node)
		}
	}
	stale, err := inv.staleIDs()
	if err != nil {
		return err
	}
	return c.remove(ctx, stale)
}
