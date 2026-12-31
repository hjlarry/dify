package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Milvus uses the release collection layout, including the auto-generated
// integer primary key. The Dify point identity lives in metadata.doc_id.
type Milvus struct {
	URI, Database         string
	User, Password, Token string `json:"-"`
	Secure                bool
	ServerPEM, ServerName string
	Hybrid                bool
	Analyzer              string
}

var milvusName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,254}$`)

type milvusIndex struct {
	vectorHTTP
	database, collection, dataset string
}

func (v Milvus) open(k domain.Index) (milvusIndex, error) {
	var bad milvusIndex
	if k.Backend != "milvus" || k.Dataset == "" || !milvusName.MatchString(k.Collection) {
		return bad, domain.ErrVectorRoute
	}
	token := v.Token
	if token == "" {
		if v.User == "" || v.Password == "" {
			return bad, domain.ErrVectorRoute
		}
		token = v.User + ":" + v.Password
	}
	uri := v.URI
	if v.Secure && strings.HasPrefix(uri, "http://") {
		uri = "https://" + strings.TrimPrefix(uri, "http://")
	}
	h, err := newVectorHTTP(domain.VectorEndpoint{URL: uri, Key: "Bearer " + token}, "Authorization", 20*time.Second)
	if err != nil {
		return bad, err
	}
	if v.Secure {
		if err = h.configureTLS(v.ServerPEM, v.ServerName); err != nil {
			return bad, err
		}
	}
	db := v.Database
	if db == "" {
		db = "default"
	}
	return milvusIndex{h, db, k.Collection, k.Dataset}, nil
}

func (c milvusIndex) call(ctx context.Context, op string, req fields, out any) error {
	req["collectionName"], req["dbName"] = c.collection, c.database
	var reply struct {
		Code *int
		Data json.RawMessage
	}
	if err := c.request(ctx, "POST", "/v2/vectordb/"+op, req, &reply); err != nil {
		if errors.Is(err, errNoCollection) {
			return domain.ErrVectorStore
		}
		return err
	}
	if reply.Code == nil {
		return domain.ErrVectorStore
	}
	if *reply.Code == 100 {
		return errNoCollection
	}
	if *reply.Code != 0 || len(reply.Data) == 0 || string(reply.Data) == "null" || out != nil && json.Unmarshal(reply.Data, out) != nil {
		return domain.ErrVectorStore
	}
	return nil
}

func (c milvusIndex) describe(ctx context.Context) (sparse bool, err error) {
	var info struct {
		CollectionName string
		AutoID         bool
		Fields         []struct{ Name string }
	}
	if err = c.call(ctx, "collections/describe", fields{}, &info); err != nil {
		return false, err
	}
	if info.CollectionName != c.collection || !info.AutoID {
		return false, domain.ErrVectorRoute
	}
	for _, field := range info.Fields {
		if field.Name == "sparse_vector" {
			return true, nil
		}
	}
	return false, nil
}

func (v Milvus) ensure(ctx context.Context, c milvusIndex, dim int) error {
	if _, err := c.describe(ctx); !errors.Is(err, errNoCollection) {
		return err
	}
	text := fields{"max_length": 65535, "enable_analyzer": v.Hybrid}
	cols := []fields{
		{"fieldName": "metadata", "dataType": "JSON"},
		{"fieldName": "page_content", "dataType": "VarChar", "elementTypeParams": text},
		{"fieldName": "id", "dataType": "Int64", "isPrimary": true},
		{"fieldName": "vector", "dataType": "FloatVector", "elementTypeParams": fields{"dim": dim}},
	}
	schema := fields{"autoID": true, "enableDynamicField": false}
	indexes := []fields{{"fieldName": "vector", "indexName": "vector", "metricType": "IP", "indexType": "HNSW", "params": fields{"M": 8, "efConstruction": 64}}}
	if v.Hybrid {
		if raw := strings.TrimSpace(v.Analyzer); raw != "" {
			var params fields
			if json.Unmarshal([]byte(raw), &params) != nil || params == nil {
				return domain.ErrVectorRoute
			}
			text["analyzer_params"] = params
		}
		cols = append(cols, fields{"fieldName": "sparse_vector", "dataType": "SparseFloatVector"})
		schema["functions"] = []fields{{"name": "text_bm25_emb", "type": "BM25", "inputFieldNames": []string{"page_content"}, "outputFieldNames": []string{"sparse_vector"}, "params": fields{}}}
		indexes = append(indexes, fields{"fieldName": "sparse_vector", "indexName": "sparse_vector", "metricType": "BM25", "indexType": "AUTOINDEX"})
	}
	schema["fields"] = cols
	req := fields{"schema": schema, "indexParams": indexes, "params": fields{"consistencyLevel": "Session"}}
	if err := c.call(ctx, "collections/create", req, nil); err != nil {
		return err
	}
	// Creation returns while the indexes are loading. Wait before looking up old IDs.
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		var state struct{ LoadState string }
		if err := c.call(wait, "collections/get_load_state", fields{}, &state); err != nil {
			return err
		}
		switch state.LoadState {
		case "LoadStateLoaded":
			return nil
		case "LoadStateLoading", "LoadStateNotLoad":
		default:
			return domain.ErrVectorStore
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (c milvusIndex) filter(key string, ids []string) string {
	owner, _ := json.Marshal(c.dataset)
	filter := `metadata["dataset_id"] == ` + string(owner)
	if len(ids) > 0 {
		values, _ := json.Marshal(ids)
		filter += ` and metadata["` + key + `"] in ` + string(values)
	}
	return filter
}

type milvusRow struct {
	ID       json.Number
	Metadata json.RawMessage
	Content  string `json:"page_content"`
	Distance *float64
}

// Version 2.6 returns JSON fields as encoded strings over REST.
func (r milvusRow) point(dataset string) (domain.Point, error) {
	var p domain.Point
	raw := r.Metadata
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return p, domain.ErrVectorStore
		}
		raw = []byte(s)
	}
	if json.Unmarshal(raw, &p.VectorMetadata) != nil || p.Dataset != dataset || p.Node == "" {
		return p, domain.ErrVectorStore
	}
	p.Content = r.Content
	return p, nil
}

func (v Milvus) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	c, err := v.open(k)
	if err != nil {
		return nil, err
	}
	req := fields{"limit": q.Limit, "filter": c.filter("document_id", q.Documents), "outputFields": []string{"page_content", "metadata"}, "consistencyLevel": "Strong"}
	if len(q.Vector) > 0 {
		req["annsField"], req["data"] = "vector", [][]float64{q.Vector}
	} else {
		if !v.Hybrid {
			return nil, nil
		}
		sparse, err := c.describe(ctx)
		if errors.Is(err, errNoCollection) {
			return nil, nil
		}
		if err != nil || !sparse {
			return nil, err
		}
		req["annsField"], req["data"] = "sparse_vector", []string{q.Text}
	}
	var rows []milvusRow
	err = c.call(ctx, "entities/search", req, &rows)
	if errors.Is(err, errNoCollection) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.Point, 0, len(rows))
	for _, r := range rows {
		p, err := r.point(k.Dataset)
		if err != nil || r.Distance == nil || p.Document == "" || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
			continue
		}
		if *r.Distance <= q.Threshold {
			continue
		}
		p.Score = *r.Distance
		out = append(out, p)
	}
	return out, nil
}

// Scan by immutable primary key. Deep offset paging is capped by Milvus.
// For migration we check the independent count before removing any row.
func (c milvusIndex) scan(ctx context.Context, nodes []string, visit func(int64, string)) error {
	filter := c.filter("doc_id", nodes)
	var last int64
	count := 0
	for {
		page := filter
		if count > 0 {
			page += " and id > " + strconv.FormatInt(last, 10)
		}
		var rows []milvusRow
		if err := c.call(ctx, "entities/query", fields{"filter": page, "outputFields": []string{"id", "metadata"}, "limit": 256, "consistencyLevel": "Strong"}, &rows); err != nil {
			return err
		}
		for _, row := range rows {
			id, err := row.ID.Int64()
			if err != nil || id <= last {
				return domain.ErrVectorStore
			}
			p, err := row.point(c.dataset)
			if err != nil || len(nodes) > 0 && !slices.Contains(nodes, p.Node) {
				return domain.ErrVectorStore
			}
			visit(id, p.Node)
			last = id
			count++
		}
		if len(rows) < 256 {
			break
		}
	}
	if len(nodes) == 0 {
		var totals []struct {
			Count *int `json:"count(*)"`
		}
		if err := c.call(ctx, "entities/query", fields{"filter": filter, "outputFields": []string{"count(*)"}, "consistencyLevel": "Strong"}, &totals); err != nil {
			return err
		}
		if len(totals) != 1 || totals[0].Count == nil || *totals[0].Count != count {
			return domain.ErrVectorStore
		}
	}
	return nil
}

func (c milvusIndex) remove(ctx context.Context, ids []int64) error {
	for batch := range slices.Chunk(ids, 256) {
		values, _ := json.Marshal(batch)
		if err := c.call(ctx, "entities/delete", fields{"filter": c.filter("", nil) + " and id in " + string(values)}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (v Milvus) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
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
	if err = v.ensure(ctx, c, len(points[0].Vector)); err != nil {
		return err
	}
	for start := 0; start < len(points); start += 128 {
		end := min(len(points), start+128)
		// AutoID collections cannot upsert by doc_id. Only remove the old
		// physical IDs after acknowledgement. A retry also clears duplicates
		// left behind by a failed or interrupted replacement.
		var old []int64
		if err = c.scan(ctx, ids[start:end], func(id int64, _ string) { old = append(old, id) }); err != nil {
			return err
		}
		data := make([]fields, 0, end-start)
		for _, p := range points[start:end] {
			data = append(data, fields{"metadata": p.VectorMetadata, "page_content": p.Content, "vector": p.Vector})
		}
		var inserted struct{ InsertCount int }
		if err = c.call(ctx, "entities/insert", fields{"data": data}, &inserted); err != nil {
			return err
		}
		if inserted.InsertCount != len(data) {
			return domain.ErrVectorStore
		}
		if err = c.remove(ctx, old); err != nil {
			return err
		}
	}
	return nil
}

func (v Milvus) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(ids, 256) {
		err = c.call(ctx, "entities/delete", fields{"filter": c.filter("doc_id", batch)}, nil)
		if errors.Is(err, errNoCollection) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (v Milvus) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v Milvus) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	c, err := v.open(k)
	if err != nil {
		return err
	}
	keep := make(map[string]int64, len(nodes))
	for _, node := range nodes {
		if _, ok := keep[node]; ok || node == "" {
			return domain.ErrVectorStore
		}
		keep[node] = 0
	}
	var stale []int64
	err = c.scan(ctx, nil, func(id int64, node string) {
		if previous, want := keep[node]; want {
			if previous != 0 {
				stale = append(stale, previous)
			}
			keep[node] = id
		} else {
			stale = append(stale, id)
		}
	})
	if len(nodes) == 0 && errors.Is(err, errNoCollection) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, id := range keep {
		if id == 0 {
			return domain.ErrVectorStore
		}
	}
	return c.remove(ctx, stale)
}
