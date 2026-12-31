package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"

	ots "github.com/aliyun/aliyun-tablestore-go-sdk/tablestore"
	"github.com/aliyun/aliyun-tablestore-go-sdk/tablestore/otsprotocol"
	"github.com/aliyun/aliyun-tablestore-go-sdk/tablestore/search"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/protoadapt"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type TableStore struct {
	Endpoint, Instance string
	KeyID, Secret      string `json:"-"`
	Normalize          bool
}

type otsTransport struct{ ctx context.Context }

func (t otsTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// Do not forward the provider signature on redirects. The SDK supplies
	// its own per-request timeout and does not expose a context argument.
	if r.Response != nil {
		return nil, domain.ErrVectorStore
	}
	resp, err := http.DefaultTransport.RoundTrip(r.WithContext(t.ctx))
	if err != nil || resp.StatusCode != http.StatusOK || r.URL.Path != "/Search" {
		return resp, err
	}
	// v1.9.5 calls log.Fatal on a row/score count mismatch, and assumes
	// these optional protobuf fields are present. Reject partial results first.
	const limit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	closeErr := resp.Body.Close()
	var data otsprotocol.SearchResponse
	if err != nil || closeErr != nil || len(raw) > limit || proto.Unmarshal(raw, protoadapt.MessageV2Of(&data)) != nil || data.TotalHits == nil || !data.GetIsAllSucceeded() || len(data.SearchHits) != len(data.Rows) {
		return nil, domain.ErrVectorStore
	}
	for i, row := range data.Rows {
		if len(row) <= 4 || data.SearchHits[i] == nil || data.SearchHits[i].Score == nil {
			return nil, domain.ErrVectorStore
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return resp, nil
}

type otsIndex struct {
	*ots.TableStoreClient
	table, name, dataset string
}

func (v TableStore) open(ctx context.Context, k domain.Index) (*otsIndex, error) {
	endpoint := strings.TrimSuffix(v.Endpoint, "/")
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return nil, domain.ErrVectorRoute
	}
	host := u.Hostname()
	localHTTP := u.Scheme == "http" && (host == "127.0.0.1" || host == "::1" || host == "localhost")
	if u.Scheme != "https" && !localHTTP ||
		v.Instance == "" || v.KeyID == "" || v.Secret == "" || k.Dataset == "" || !collectionName.MatchString(k.Collection) {
		return nil, domain.ErrVectorRoute
	}
	cfg := ots.NewDefaultTableStoreConfig()
	cfg.RetryTimes = 0
	cfg.Transport = otsTransport{ctx}
	client := ots.NewClientWithConfig(endpoint, v.Instance, v.KeyID, v.Secret, "", cfg)
	return &otsIndex{client, k.Collection, k.Collection + "_idx", k.Dataset}, nil
}

func (c *otsIndex) exists() (bool, error) {
	tables, err := c.ListTable()
	if err != nil {
		return false, err
	}
	return slices.Contains(tables.TableNames, c.table), nil
}

func (c *otsIndex) ensure(dim int) error {
	has, err := c.exists()
	if err != nil {
		return err
	}
	if !has {
		meta := &ots.TableMeta{TableName: c.table}
		meta.AddPrimaryKeyColumn("id", ots.PrimaryKeyType_STRING)
		if _, err = c.CreateTable(&ots.CreateTableRequest{TableMeta: meta, TableOption: &ots.TableOption{TimeToAlive: -1, MaxVersion: 1}, ReservedThroughput: &ots.ReservedThroughput{}}); err != nil {
			return err
		}
	}
	list, err := c.ListSearchIndex(&ots.ListSearchIndexRequest{TableName: c.table})
	if err != nil {
		return err
	}
	for _, entry := range list.IndexInfo {
		if entry == nil || entry.IndexName != c.name {
			continue
		}
		desc, err := c.DescribeSearchIndex(&ots.DescribeSearchIndexRequest{TableName: c.table, IndexName: c.name})
		if err != nil || desc.Schema == nil {
			return domain.ErrVectorStore
		}
		for _, field := range desc.Schema.FieldSchemas {
			if field != nil && field.FieldName != nil && *field.FieldName == "vector" && field.FieldType == ots.FieldType_VECTOR {
				opts := field.VectorOptions
				if opts != nil && opts.Dimension != nil && int(*opts.Dimension) == dim && opts.VectorMetricType != nil && *opts.VectorMetricType == ots.VectorMetricType_COSINE {
					return nil
				}
			}
		}
		return domain.ErrVectorStore
	}
	yes, no := true, false
	content, vector, metadata, tags := "page_content", "vector", "metadata", "metadata_tags"
	analyzer := ots.Analyzer_MaxWord
	size := int32(dim)
	schema := &ots.IndexSchema{FieldSchemas: []*ots.FieldSchema{
		{FieldName: &content, FieldType: ots.FieldType_TEXT, Analyzer: &analyzer, Index: &yes, EnableSortAndAgg: &no, Store: &no},
		{FieldName: &vector, FieldType: ots.FieldType_VECTOR, VectorOptions: &ots.VectorOptions{VectorDataType: ots.VectorDataType_FLOAT_32.Enum(), VectorMetricType: ots.VectorMetricType_COSINE.Enum(), Dimension: &size}},
		{FieldName: &metadata, FieldType: ots.FieldType_KEYWORD, Index: &yes, Store: &no},
		{FieldName: &tags, FieldType: ots.FieldType_KEYWORD, Index: &yes, Store: &no, IsArray: &yes},
	}}
	_, err = c.CreateSearchIndex(&ots.CreateSearchIndexRequest{TableName: c.table, IndexName: c.name, IndexSchema: schema})
	return err
}

func otsKey(id string) *ots.PrimaryKey {
	key := &ots.PrimaryKey{}
	key.AddPrimaryKeyColumn("id", id)
	return key
}
func otsID(key *ots.PrimaryKey) string {
	if key == nil || len(key.PrimaryKeys) != 1 || key.PrimaryKeys[0] == nil || key.PrimaryKeys[0].ColumnName != "id" {
		return ""
	}
	id, _ := key.PrimaryKeys[0].Value.(string)
	return id
}

func otsColumn(cols []*ots.AttributeColumn, name string) (string, bool) {
	for _, col := range cols {
		if col != nil && col.ColumnName == name {
			val, ok := col.Value.(string)
			return val, ok
		}
	}
	return "", false
}

func otsMetadata(key *ots.PrimaryKey, cols []*ots.AttributeColumn) (domain.VectorMetadata, string, error) {
	var m domain.VectorMetadata
	raw, _ := otsColumn(cols, "metadata")
	if json.Unmarshal([]byte(raw), &m) != nil || m.Node == "" || m.Node != otsID(key) || m.Dataset == "" || m.Document == "" {
		return m, "", domain.ErrVectorStore
	}
	return m, raw, nil
}

// The primary key is just doc_id. Require the exact metadata we read so
// a concurrent reassignment cannot be overwritten or pruned.
func otsCondition(raw string) *ots.RowCondition {
	if raw == "" {
		return &ots.RowCondition{RowExistenceExpectation: ots.RowExistenceExpectation_EXPECT_NOT_EXIST}
	}
	equal := ots.NewSingleColumnCondition("metadata", ots.CT_EQUAL, raw)
	equal.FilterIfMissing = true
	equal.LatestVersionOnly = true
	return &ots.RowCondition{RowExistenceExpectation: ots.RowExistenceExpectation_EXPECT_EXIST, ColumnCondition: equal}
}

func (c *otsIndex) current(id string) (string, error) {
	row, err := c.GetRow(&ots.GetRowRequest{SingleRowQueryCriteria: &ots.SingleRowQueryCriteria{TableName: c.table, PrimaryKey: otsKey(id), ColumnsToGet: []string{"metadata"}, MaxVersion: 1}})
	if err != nil {
		return "", err
	}
	if len(row.PrimaryKey.PrimaryKeys) == 0 && len(row.Columns) == 0 {
		return "", nil
	}
	m, raw, err := otsMetadata(&row.PrimaryKey, row.Columns)
	if err != nil || m.Node != id || m.Dataset != c.dataset {
		return "", domain.ErrVectorStore
	}
	return raw, nil
}

func otsTags(m domain.VectorMetadata) []string {
	tags := []string{"doc_id=" + m.Node, "doc_hash=" + m.Hash, "dataset_id=" + m.Dataset, "document_id=" + m.Document}
	if m.Type != "" {
		tags = append(tags, "doc_type="+m.Type)
	}
	if m.Summary {
		tags = append(tags, "is_summary=True")
	}
	if m.Original != "" {
		tags = append(tags, "original_chunk_id="+m.Original)
	}
	return tags
}

func (v TableStore) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	if _, err := vectorPointIDs(k.Dataset, points); err != nil {
		return err
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if err = c.ensure(len(points[0].Vector)); err != nil {
		return vectorDBError(ctx, err)
	}
	for _, p := range points {
		vector, err := json.Marshal(p.Vector)
		if err != nil {
			return domain.ErrEmbedding
		}
		raw, err := c.current(p.Node)
		if err != nil {
			return vectorDBError(ctx, err)
		}
		meta, _ := json.Marshal(p.VectorMetadata)
		tags, _ := json.Marshal(otsTags(p.VectorMetadata))
		row := &ots.PutRowChange{TableName: c.table, PrimaryKey: otsKey(p.Node), Condition: otsCondition(raw)}
		row.AddColumn("page_content", p.Content)
		row.AddColumn("vector", string(vector))
		row.AddColumn("metadata", string(meta))
		row.AddColumn("metadata_tags", string(tags))
		if _, err = c.PutRow(&ots.PutRowRequest{PutRowChange: row}); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	return nil
}

func (v TableStore) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (c *otsIndex) remove(id, raw string) error {
	if raw == "" {
		return nil
	}
	_, err := c.DeleteRow(&ots.DeleteRowRequest{DeleteRowChange: &ots.DeleteRowChange{TableName: c.table, PrimaryKey: otsKey(id), Condition: otsCondition(raw)}})
	return err
}
func (v TableStore) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if ok, err := c.exists(); err != nil || !ok {
		return vectorDBError(ctx, err)
	}
	for _, id := range ids {
		raw, err := c.current(id)
		if err != nil {
			return vectorDBError(ctx, err)
		}
		if err = c.remove(id, raw); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	return nil
}

func (v TableStore) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	c, err := v.open(ctx, k)
	if err != nil {
		return nil, err
	}
	if q.Limit <= 0 || q.Limit > math.MaxInt32 {
		return nil, domain.ErrVectorStore
	}
	top := int32(q.Limit)
	filters := &search.BoolQuery{FilterQueries: []search.Query{&search.TermQuery{FieldName: "metadata_tags", Term: "dataset_id=" + k.Dataset}}}
	if len(q.Documents) > 0 {
		terms := &search.TermsQuery{FieldName: "metadata_tags"}
		for _, doc := range q.Documents {
			terms.Terms = append(terms.Terms, "document_id="+doc)
		}
		filters.FilterQueries = append(filters.FilterQueries, terms)
	}
	var query search.Query = filters
	if len(q.Vector) > 0 {
		vec := make([]float32, len(q.Vector))
		for i, n := range q.Vector {
			vec[i] = float32(n)
		}
		query = &search.KnnVectorQuery{FieldName: "vector", TopK: &top, Float32QueryVector: vec, Filter: filters}
	} else {
		filters.MustQueries = []search.Query{&search.MatchQuery{FieldName: "page_content", Text: q.Text}}
	}
	order := &search.Sort{Sorters: []search.Sorter{&search.ScoreSort{Order: search.SortOrder_DESC.Enum()}}}
	resp, err := c.Search(&ots.SearchRequest{TableName: c.table, IndexName: c.name, SearchQuery: search.NewSearchQuery().SetQuery(query).SetLimit(top).SetSort(order), ColumnsToGet: &ots.ColumnsToGet{ReturnAllFromIndex: true}})
	if err != nil || !resp.IsAllSuccess || len(resp.SearchHits) != len(resp.Rows) {
		return nil, vectorDBError(ctx, domain.ErrVectorStore)
	}
	out := make([]domain.Point, 0, len(resp.SearchHits))
	for _, hit := range resp.SearchHits {
		if hit == nil || hit.Row == nil || hit.Score == nil || math.IsNaN(*hit.Score) || math.IsInf(*hit.Score, 0) {
			return nil, domain.ErrVectorStore
		}
		m, _, err := otsMetadata(hit.Row.PrimaryKey, hit.Row.Columns)
		text, ok := otsColumn(hit.Row.Columns, "page_content")
		if err != nil || !ok || m.Dataset != k.Dataset || len(q.Documents) > 0 && !slices.Contains(q.Documents, m.Document) {
			return nil, domain.ErrVectorStore
		}
		p := domain.Point{VectorMetadata: m, Content: text}
		if len(q.Vector) > 0 {
			p.Score = *hit.Score
			if p.Score < q.Threshold {
				continue
			}
		} else if v.Normalize {
			p.Score = max(0, 1-math.Exp(-0.15**hit.Score))
			if p.Score > 0 && p.Score <= q.Threshold {
				continue
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// Search index synchronization is asynchronous. Check every primary key
// in the table before removing any stale points from this dataset.
func (v TableStore) VerifyAndPrune(ctx context.Context, k domain.Index, ids []string) error {
	inventory, err := newVectorInventory(ids)
	if err != nil {
		return err
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	has, err := c.exists()
	if err != nil {
		return vectorDBError(ctx, err)
	}
	if !has {
		_, err = inventory.staleIDs()
		return err
	}
	start, end := &ots.PrimaryKey{}, &ots.PrimaryKey{}
	start.AddPrimaryKeyColumnWithMinValue("id")
	end.AddPrimaryKeyColumnWithMaxValue("id")
	stale := map[string]string{}
	last := ""
	for {
		resp, err := c.GetRange(&ots.GetRangeRequest{RangeRowQueryCriteria: &ots.RangeRowQueryCriteria{TableName: c.table, ColumnsToGet: []string{"metadata"}, StartPrimaryKey: start, EndPrimaryKey: end, Direction: ots.FORWARD, MaxVersion: 1, Limit: 256}})
		if err != nil {
			return vectorDBError(ctx, err)
		}
		for _, row := range resp.Rows {
			if row == nil {
				return domain.ErrVectorStore
			}
			m, raw, err := otsMetadata(row.PrimaryKey, row.Columns)
			if err != nil || m.Node <= last || m.Node < otsID(start) {
				return domain.ErrVectorStore
			}
			last = m.Node
			if m.Dataset != k.Dataset {
				continue
			}
			_, expected := inventory.remaining[m.Node]
			if err = inventory.observe(m.Node); err != nil {
				return err
			}
			if !expected {
				stale[m.Node] = raw
			}
		}
		if resp.NextStartPrimaryKey == nil {
			break
		}
		next := otsID(resp.NextStartPrimaryKey)
		if next <= last || next <= otsID(start) {
			return domain.ErrVectorStore
		}
		start = resp.NextStartPrimaryKey
	}
	obsolete, err := inventory.staleIDs()
	if err != nil {
		return err
	}
	for _, id := range obsolete {
		if err = c.remove(id, stale[id]); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	return nil
}
