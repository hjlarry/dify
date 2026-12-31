package adapter

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Baidu uses the Mochow v1 row API. Keep the 1.21.1 HNSW (IP),
// JSON filtering and case-sensitive BM25 indexes on the same table.
type Baidu struct {
	Endpoint, Account, Database string
	APIKey                      string `json:"-"`
	Timeout, CreateTimeout      time.Duration
	Shards, Replicas, Increment int
	Ratio                       float64
	Analyzer, ParseMode         string
}

type mochow struct {
	vectorHTTP
	Baidu
	table, dataset string
}

func (v Baidu) open(k domain.Index) (*mochow, error) {
	if v.Account == "" || v.APIKey == "" || v.Database == "" || !collectionName.MatchString(k.Dataset) || !collectionName.MatchString(k.Collection) || strings.ContainsAny(v.Account, "&\r\n") || strings.ContainsAny(v.APIKey, "&\r\n") {
		return nil, domain.ErrVectorRoute
	}
	ep := domain.VectorEndpoint{URL: v.Endpoint, Key: "Bearer account=" + v.Account + "&api_key=" + v.APIKey}
	client, err := newVectorHTTP(ep, "Authorization", v.Timeout)
	if err != nil {
		return nil, err
	}
	return &mochow{client, v, strings.ToLower(k.Collection), k.Dataset}, nil
}

type mochowReply struct {
	Code              *int
	Databases, Tables []string
	Table             struct {
		State  string
		Schema struct {
			Fields []struct {
				FieldName, FieldType string
				Dimension            int
			}
			Indexes []struct{ IndexName, IndexType, Field, MetricType string }
		}
	}
	Index         struct{ State string }
	AffectedCount int
	Rows          json.RawMessage
	IsTruncated   *bool
	NextMarker    map[string]string
}

func (c *mochow) post(ctx context.Context, path string, req fields) (mochowReply, error) {
	var resp mochowReply
	var body any
	if req != nil {
		body = req
		req["database"] = c.Database
		if path != "database?create" && path != "table?list" {
			req["table"] = c.table
		}
	}
	if err := c.request(ctx, http.MethodPost, "/v1/"+path, body, &resp); err != nil {
		return resp, vectorDBError(ctx, err)
	}
	if resp.Code == nil || *resp.Code != 0 {
		return resp, domain.ErrVectorStore
	}
	return resp, nil
}

func (c *mochow) exists(ctx context.Context, createDB bool) (bool, error) {
	list, err := c.post(ctx, "database?list", nil)
	if err != nil {
		return false, err
	}
	if !slices.Contains(list.Databases, c.Database) {
		if !createDB {
			return false, nil
		}
		_, err = c.post(ctx, "database?create", fields{})
		return false, err
	}
	list, err = c.post(ctx, "table?list", fields{})
	if err != nil {
		return false, err
	}
	return slices.Contains(list.Tables, c.table), nil
}

func (c *mochow) definition(dim int) fields {
	analyzer := c.Analyzer
	if analyzer != "ENGLISH_ANALYZER" && analyzer != "CHINESE_ANALYZER" {
		analyzer = "DEFAULT_ANALYZER"
	}
	mode := c.ParseMode
	if mode != "FINE_MODE" {
		mode = "COARSE_MODE"
	}
	return fields{
		"description": "Table for Dify", "replication": c.Replicas, "enableDynamicField": false,
		"partition": fields{"partitionType": "HASH", "partitionNum": c.Shards},
		"schema": fields{
			"fields": []fields{
				{"fieldName": "id", "fieldType": "STRING", "notNull": true, "primaryKey": true, "partitionKey": true},
				{"fieldName": "page_content", "fieldType": "TEXT", "notNull": false},
				{"fieldName": "metadata", "fieldType": "JSON", "notNull": false},
				{"fieldName": "vector", "fieldType": "FLOAT_VECTOR", "notNull": true, "dimension": dim},
			},
			"indexes": []fields{
				{"indexName": "vector_idx", "indexType": "HNSW", "field": "vector", "metricType": "IP", "autoBuild": true, "params": fields{"M": 16, "efConstruction": 200},
					"autoBuildPolicy": fields{"policyType": "ROW_COUNT_INCREMENT", "rowCountIncrement": c.Increment, "rowCountIncrementRatio": c.Ratio}},
				{"indexName": "filtering_idx", "indexType": "FILTERING", "fields": []fields{{"field": "metadata"}}},
				{"indexName": "content_inverted_idx", "indexType": "INVERTED", "fields": []string{"page_content"}, "params": fields{"analyzer": analyzer, "parseMode": mode, "analyzerCaseSensitive": true}, "fieldsIndexAttributes": []string{"ATTRIBUTE_ANALYZED"}},
			},
		},
	}
}

func (c *mochow) ready(ctx context.Context, timeout time.Duration, index bool) (mochowReply, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	path, req := "table?desc", fields{}
	if index {
		path = "index?desc"
		req["indexName"] = "vector_idx"
	}
	for {
		resp, err := c.post(ctx, path, req)
		if err != nil {
			return resp, err
		}
		state := resp.Table.State
		if index {
			state = resp.Index.State
		}
		switch state {
		case "NORMAL":
			return resp, nil
		case "CREATING", "BUILDING":
		default:
			return resp, domain.ErrVectorStore
		}
		select {
		case <-ctx.Done():
			return resp, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (c *mochow) ensure(ctx context.Context, dim int) error {
	has, err := c.exists(ctx, true)
	if err != nil {
		return err
	}
	if !has {
		if _, err = c.post(ctx, "table?create", c.definition(dim)); err != nil {
			return err
		}
	}
	desc, err := c.ready(ctx, c.CreateTimeout, false)
	if err != nil {
		return err
	}
	var vector, index bool
	for _, f := range desc.Table.Schema.Fields {
		if f.FieldName == "vector" {
			vector = f.FieldType == "FLOAT_VECTOR" && f.Dimension == dim
		}
	}
	for _, i := range desc.Table.Schema.Indexes {
		if i.IndexName == "vector_idx" {
			index = i.IndexType == "HNSW" && i.Field == "vector" && i.MetricType == "IP"
		}
	}
	if !vector || !index {
		return domain.ErrVectorStore
	}
	if !has {
		if _, err = c.post(ctx, "index?rebuild", fields{"indexName": "vector_idx"}); err != nil {
			return err
		}
	}
	_, err = c.ready(ctx, time.Hour, true)
	return err
}

type mochowRow struct {
	ID       string          `json:"id"`
	Content  string          `json:"page_content"`
	Metadata json.RawMessage `json:"metadata"`
	Vector   []float64       `json:"vector,omitempty"`
}

func (r mochowRow) point() (domain.Point, error) {
	meta := r.Metadata
	if len(meta) > 0 && meta[0] == '"' {
		var s string
		if json.Unmarshal(meta, &s) != nil {
			return domain.Point{}, domain.ErrVectorStore
		}
		meta = []byte(s)
	}
	p := domain.Point{Content: r.Content}
	if json.Unmarshal(meta, &p.VectorMetadata) != nil || !collectionName.MatchString(r.ID) || p.Node != r.ID || p.Document == "" || p.Dataset == "" {
		return domain.Point{}, domain.ErrVectorStore
	}
	return p, nil
}

func mochowIn(field string, ids []string) (string, error) {
	if len(ids) == 0 {
		return "", domain.ErrVectorStore
	}
	for _, id := range ids {
		if !collectionName.MatchString(id) {
			return "", domain.ErrVectorStore
		}
	}
	return field + " IN('" + strings.Join(ids, "', '") + "')", nil
}
func (c *mochow) scope() string { return `metadata["dataset_id"] = "` + c.dataset + `"` }

func (v Baidu) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	c, err := v.open(k)
	if err != nil {
		return nil, err
	}
	filter := c.scope()
	if len(q.Documents) > 0 {
		clause, err := mochowIn(`metadata["document_id"]`, q.Documents)
		if err != nil {
			return nil, err
		}
		filter += " AND " + clause
	}
	req := fields{"projections": []string{"id", "page_content", "metadata"}, "readConsistency": "EVENTUAL"}
	if len(q.Vector) > 0 {
		req["anns"] = fields{"vectorField": "vector", "vectorFloats": q.Vector, "filter": filter, "params": fields{"ef": max(20, q.Limit), "limit": q.Limit, "pruning": true}}
		req["retrieveVector"] = false
	} else {
		req["BM25SearchParams"] = fields{"indexName": "content_inverted_idx", "searchText": q.Text}
		req["limit"] = q.Limit
		req["filter"] = filter
	}
	resp, err := c.post(ctx, "row?search", req)
	if err != nil {
		return nil, err
	}
	var hits []struct {
		Row   mochowRow
		Score float64
	}
	if json.Unmarshal(resp.Rows, &hits) != nil || hits == nil || len(hits) > q.Limit {
		return nil, domain.ErrVectorStore
	}
	out := make([]domain.Point, 0, len(hits))
	for _, hit := range hits {
		p, err := hit.Row.point()
		if err != nil || p.Dataset != k.Dataset || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
			return nil, domain.ErrVectorStore
		}
		if hit.Score >= q.Threshold {
			p.Score = hit.Score
			out = append(out, p)
		}
	}
	return out, nil
}

// Select reads primary rows, independent of the asynchronous vector index.
// Require a complete chain of markers before pruning or replacing IDs.
func (c *mochow) scan(ctx context.Context, filter string, visit func(string) error) error {
	req := fields{"readConsistency": "STRONG", "limit": 256, "projections": []string{"id", "metadata"}, "filter": filter}
	seen := map[string]bool{}
	for {
		resp, err := c.post(ctx, "row?select", req)
		if err != nil {
			return err
		}
		var rows []mochowRow
		if resp.IsTruncated == nil || json.Unmarshal(resp.Rows, &rows) != nil || rows == nil {
			return domain.ErrVectorStore
		}
		for _, r := range rows {
			p, err := r.point()
			if err != nil || p.Dataset != c.dataset {
				return domain.ErrVectorStore
			}
			if err = visit(p.Node); err != nil {
				return err
			}
		}
		if !*resp.IsTruncated {
			return nil
		}
		next := resp.NextMarker["id"]
		if !collectionName.MatchString(next) || seen[next] {
			return domain.ErrVectorStore
		}
		seen[next] = true
		req["marker"] = resp.NextMarker
	}
}

func (v Baidu) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	if err = c.ensure(ctx, len(points[0].Vector)); err != nil {
		return err
	}
	for batch := range slices.Chunk(ids, 256) {
		f, err := mochowIn("id", batch)
		if err != nil {
			return err
		}
		// id is the whole primary key, so check existing ownership without
		// restricting the lookup to the destination dataset.
		if err = c.scan(ctx, f, func(id string) error {
			if !slices.Contains(batch, id) {
				return domain.ErrVectorStore
			}
			return nil
		}); err != nil {
			return err
		}
	}
	for batch := range slices.Chunk(points, 1000) {
		rows := make([]mochowRow, 0, len(batch))
		for _, p := range batch {
			meta, _ := json.Marshal(p.VectorMetadata)
			rows = append(rows, mochowRow{ID: p.Node, Metadata: meta, Content: p.Content, Vector: p.Vector})
		}
		resp, err := c.post(ctx, "row?upsert", fields{"rows": rows})
		if err != nil {
			return err
		}
		if resp.AffectedCount != len(rows) {
			return domain.ErrVectorStore
		}
	}
	return nil
}
func (v Baidu) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (c *mochow) remove(ctx context.Context, ids []string) error {
	for batch := range slices.Chunk(ids, 256) {
		f, err := mochowIn("id", batch)
		if err != nil {
			return err
		}
		if _, err = c.post(ctx, "row?delete", fields{"filter": c.scope() + " AND " + f}); err != nil {
			return err
		}
	}
	return nil
}

func (v Baidu) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	if ok, err := c.exists(ctx, false); err != nil || !ok {
		return err
	}
	return c.remove(ctx, ids)
}

func (v Baidu) VerifyAndPrune(ctx context.Context, k domain.Index, ids []string) error {
	inv, err := newVectorInventory(ids)
	if err != nil {
		return err
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	has, err := c.exists(ctx, false)
	if err != nil {
		return err
	}
	if has {
		if err = c.scan(ctx, c.scope(), inv.observe); err != nil {
			return err
		}
	}
	stale, err := inv.staleIDs()
	if err != nil {
		return err
	}
	return c.remove(ctx, stale)
}
