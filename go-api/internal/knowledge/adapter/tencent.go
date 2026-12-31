package adapter

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"math"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	pb "github.com/tencent/vectordatabase-sdk-go/tcvectordb/olama"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
)

type Tencent struct {
	Endpoint, Username, Database string
	Key                          string `json:"-"`
	Timeout                      time.Duration
	Shards, Replicas             int
	Sparse                       func() (*keyword.TencentBM25, error)
}

type tencentIndex struct {
	pb.SearchEngineClient
	conn               *grpc.ClientConn
	db, table, dataset string
	dim                int
	legacy, hybrid     bool
}

// tcvectordb 2.1.1 maps these protobuf messages to resource paths.
// Use the same targets as the pinned RPC client, including its gateway.
var tencentMethods = map[string]string{
	pb.SearchEngine_ListDatabases_FullMethodName:      "/database/list",
	pb.SearchEngine_CreateDatabase_FullMethodName:     "/database/create",
	pb.SearchEngine_DescribeCollection_FullMethodName: "/collection/describe",
	pb.SearchEngine_CreateCollection_FullMethodName:   "/collection/create",
	pb.SearchEngine_Upsert_FullMethodName:             "/document/upsert",
	pb.SearchEngine_Query_FullMethodName:              "/document/query",
	pb.SearchEngine_Count_FullMethodName:              "/document/count",
	pb.SearchEngine_Dele_FullMethodName:               "/document/delete",
	pb.SearchEngine_Search_FullMethodName:             "/document/search",
	pb.SearchEngine_HybridSearch_FullMethodName:       "/document/hybridSearch",
}

func (v Tencent) open(k domain.Index) (*tencentIndex, error) {
	endpoint := v.Endpoint
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" ||
		(u.Scheme != "https" && u.Scheme != "http") || v.Key == "" || v.Database == "" || v.Username == "" || strings.ContainsAny(v.Key+v.Username, "&\r\n") || !collectionName.MatchString(k.Collection) || !collectionName.MatchString(k.Dataset) {
		return nil, domain.ErrVectorRoute
	}
	port := u.Port()
	cred := insecure.NewCredentials()
	if u.Scheme == "https" {
		cred = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()})
		if port == "" {
			port = "443"
		}
	} else if port == "" {
		port = "80"
	}
	auth := "Bearer account=" + v.Username + "&api_key=" + v.Key
	invoke := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, call grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		child, cancel := context.WithTimeout(metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", auth)), v.Timeout)
		defer cancel()
		path := tencentMethods[method]
		if path == "" {
			return domain.ErrVectorRoute
		}
		return vectorDBError(ctx, call(child, path, req, reply, cc, opts...))
	}
	conn, err := grpc.NewClient("passthrough:///"+net.JoinHostPort(u.Hostname(), port), grpc.WithTransportCredentials(cred), grpc.WithDisableRetry(), grpc.WithUnaryInterceptor(invoke), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(100<<20), grpc.MaxCallSendMsgSize(100<<20)))
	if err != nil {
		return nil, domain.ErrVectorRoute
	}
	return &tencentIndex{SearchEngineClient: pb.NewSearchEngineClient(conn), conn: conn, db: v.Database, table: strings.ToLower(k.Collection), dataset: k.Dataset}, nil
}

func tcCheck(ctx context.Context, resp interface{ GetCode() int32 }, err error) error {
	if err != nil || resp.GetCode() != 0 {
		return vectorDBError(ctx, domain.ErrVectorStore)
	}
	return nil
}

// A string metadata column predates the JSON filter index. Existing
// collections retain both their metadata representation and score convention.
func (c *tencentIndex) describe(ctx context.Context) (bool, error) {
	resp, err := c.DescribeCollection(ctx, &pb.DescribeCollectionRequest{Database: c.db, Collection: c.table})
	if err == nil && resp.Code == 15302 {
		return false, nil
	}
	if err = tcCheck(ctx, resp, err); err != nil {
		return false, err
	}
	spec := resp.Collection
	if spec == nil || spec.Collection != c.table || spec.Database != "" && spec.Database != c.db {
		return false, domain.ErrVectorStore
	}
	c.dim = int(spec.Indexes["vector"].GetDimension())
	kind := spec.Indexes["metadata"].GetFieldType()
	if c.dim <= 0 || c.dim > (100<<20)/4 || kind != "string" && kind != "json" {
		return false, domain.ErrVectorStore
	}
	c.legacy = kind == "string"
	c.hybrid = spec.Indexes["sparse_vector"] != nil
	return true, nil
}

func (c *tencentIndex) ensure(ctx context.Context, v Tencent, dim int) error {
	list, err := c.ListDatabases(ctx, &pb.DatabaseRequest{})
	if err = tcCheck(ctx, list, err); err != nil {
		return err
	}
	if !slices.Contains(list.Databases, c.db) {
		made, err := c.CreateDatabase(ctx, &pb.DatabaseRequest{Database: c.db})
		if err = tcCheck(ctx, made, err); err != nil {
			return err
		}
	}
	has, err := c.describe(ctx)
	if err != nil {
		return err
	}
	if has {
		if c.dim != dim {
			return domain.ErrVectorStore
		}
		return nil
	}
	req := &pb.CreateCollectionRequest{Database: c.db, Collection: c.table, ShardNum: uint32(v.Shards), ReplicaNum: uint32(v.Replicas), Description: "Collection for Dify", Indexes: map[string]*pb.IndexColumn{
		"id":       {FieldName: "id", FieldType: "string", IndexType: "primaryKey"},
		"vector":   {FieldName: "vector", FieldType: "vector", Dimension: uint32(dim), IndexType: "HNSW", MetricType: "IP", Params: &pb.IndexParams{M: 16, EfConstruction: 200, Bits: new(uint32)}},
		"metadata": {FieldName: "metadata", FieldType: "json", IndexType: "filter"},
	}}
	if v.Sparse != nil {
		req.Indexes["sparse_vector"] = &pb.IndexColumn{FieldName: "sparse_vector", FieldType: "sparseVector", IndexType: "inverted", MetricType: "IP"}
	}
	made, err := c.CreateCollection(ctx, req)
	if err == nil && made.Code != 0 && strings.Contains(made.Msg, "fieldType:json") {
		req.Indexes["metadata"].FieldType = "string"
		made, err = c.CreateCollection(ctx, req)
		c.legacy = true
	}
	if err = tcCheck(ctx, made, err); err != nil {
		return err
	}
	c.hybrid, c.dim = v.Sparse != nil, dim
	return nil
}

type tencentMetadata struct {
	domain.VectorMetadata
	SummaryFlag json.RawMessage `json:"is_summary,omitempty"`
}

func tcPoint(doc *pb.Document) (domain.Point, error) {
	if doc == nil || doc.Id == "" {
		return domain.Point{}, domain.ErrVectorStore
	}
	f := doc.Fields["metadata"]
	raw := f.GetValJson()
	score := float64(doc.Score)
	if text := f.GetValStr(); text != nil {
		raw = text
		score = 1 - score
	}
	var meta tencentMetadata
	if json.Unmarshal(raw, &meta) != nil || meta.Node != doc.Id || meta.Dataset == "" || meta.Document == "" || math.IsNaN(score) || math.IsInf(score, 0) {
		return domain.Point{}, domain.ErrVectorStore
	}
	switch string(meta.SummaryFlag) {
	case "1", "true":
		meta.Summary = true
	case "", "0", "false", "null":
	default:
		return domain.Point{}, domain.ErrVectorStore
	}
	return domain.Point{VectorMetadata: meta.VectorMetadata, Content: string(doc.Fields["text"].GetValStr()), Score: score}, nil
}

func tcDense(v []float64) []float32 {
	out := make([]float32, len(v))
	for i, n := range v {
		out[i] = float32(n)
	}
	return out
}
func tcSparse(model *keyword.TencentBM25, text string, query bool) []*pb.SparseVecItem {
	terms := model.Encode(text, query)
	out := make([]*pb.SparseVecItem, len(terms))
	for i, t := range terms {
		out[i] = &pb.SparseVecItem{TermId: int64(t.ID), Score: float32(t.Weight)}
	}
	return out
}

func (c *tencentIndex) document(p domain.Point, model *keyword.TencentBM25) *pb.Document {
	meta := tencentMetadata{VectorMetadata: p.VectorMetadata}
	if p.Summary {
		meta.SummaryFlag = json.RawMessage("1")
	}
	raw, _ := json.Marshal(meta)
	field := &pb.Field{OneofVal: &pb.Field_ValJson{ValJson: raw}}
	if c.legacy {
		field.OneofVal = &pb.Field_ValStr{ValStr: raw}
	}
	doc := &pb.Document{Id: p.Node, Vector: tcDense(p.Vector), Fields: map[string]*pb.Field{
		"metadata": field, "text": {OneofVal: &pb.Field_ValStr{ValStr: []byte(p.Content)}},
	}}
	if model != nil {
		doc.SparseVector = tcSparse(model, p.Content, false)
	}
	return doc
}

func (c *tencentIndex) query(ctx context.Context, q *pb.QueryCond) ([]*pb.Document, error) {
	q.OutputFields = []string{"id", "metadata"}
	resp, err := c.Query(ctx, &pb.QueryRequest{Database: c.db, Collection: c.table, ReadConsistency: "strongConsistency", Query: q})
	if err = tcCheck(ctx, resp, err); err != nil {
		return nil, err
	}
	if int64(len(resp.Documents)) > q.Limit {
		return nil, domain.ErrVectorStore
	}
	return resp.Documents, nil
}

func (c *tencentIndex) owned(ctx context.Context, ids []string) ([]string, error) {
	var found []string
	for batch := range slices.Chunk(ids, 128) {
		rows, err := c.query(ctx, &pb.QueryCond{DocumentIds: batch, Limit: int64(len(batch))})
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, row := range rows {
			p, err := tcPoint(row)
			if err != nil || p.Dataset != c.dataset || !slices.Contains(batch, p.Node) || seen[p.Node] {
				return nil, domain.ErrVectorStore
			}
			seen[p.Node] = true
			found = append(found, p.Node)
		}
	}
	return found, nil
}

func (v Tencent) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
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
	defer func() { _ = c.conn.Close() }()
	if err = c.ensure(ctx, v, len(points[0].Vector)); err != nil {
		return err
	}
	var model *keyword.TencentBM25
	if c.hybrid && v.Sparse != nil {
		if model, err = v.Sparse(); err != nil {
			return domain.ErrVectorRoute
		}
	}
	if _, err = c.owned(ctx, ids); err != nil {
		return err
	}
	for batch := range slices.Chunk(points, 128) {
		req := &pb.UpsertRequest{Database: c.db, Collection: c.table, BuildIndex: true}
		for _, p := range batch {
			req.Documents = append(req.Documents, c.document(p, model))
		}
		resp, err := c.Upsert(ctx, req)
		if err = tcCheck(ctx, resp, err); err != nil {
			return err
		}
		if resp.AffectedCount != uint64(len(batch)) {
			return domain.ErrVectorStore
		}
	}
	return nil
}
func (v Tencent) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (c *tencentIndex) remove(ctx context.Context, ids []string) error {
	owned, err := c.owned(ctx, ids)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(owned, 128) {
		resp, err := c.Dele(ctx, &pb.DeleteRequest{Database: c.db, Collection: c.table, Query: &pb.QueryCond{DocumentIds: batch}})
		if err = tcCheck(ctx, resp, err); err != nil {
			return err
		}
		if resp.AffectedCount != uint64(len(batch)) {
			return domain.ErrVectorStore
		}
	}
	return nil
}

func (v Tencent) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	defer func() { _ = c.conn.Close() }()
	if has, err := c.describe(ctx); err != nil || !has {
		return err
	}
	return c.remove(ctx, ids)
}

func (c *tencentIndex) count(ctx context.Context) (uint64, error) {
	resp, err := c.Count(ctx, &pb.CountRequest{Database: c.db, Collection: c.table, Query: &pb.QueryCond{}, ReadConsistency: "strongConsistency"})
	if err = tcCheck(ctx, resp, err); err != nil {
		return 0, err
	}
	return resp.Count, nil
}

func (v Tencent) VerifyAndPrune(ctx context.Context, k domain.Index, ids []string) error {
	inv, err := newVectorInventory(ids)
	if err != nil {
		return err
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	defer func() { _ = c.conn.Close() }()
	has, err := c.describe(ctx)
	if err != nil {
		return err
	}
	if !has {
		_, err = inv.staleIDs()
		return err
	}
	total, err := c.count(ctx)
	if err != nil {
		return err
	}
	if total > math.MaxInt64 {
		return domain.ErrVectorStore
	}
	// The string metadata layout cannot filter by JSON path. Scan the
	// whole table and verify unique primary keys and counts for both layouts.
	seen := map[string]bool{}
	for offset := int64(0); offset < int64(total); {
		docs, err := c.query(ctx, &pb.QueryCond{Offset: offset, Limit: min(256, int64(total)-offset)})
		if err != nil {
			return err
		}
		if len(docs) == 0 {
			return domain.ErrVectorStore
		}
		for _, doc := range docs {
			p, err := tcPoint(doc)
			if err != nil || seen[p.Node] {
				return domain.ErrVectorStore
			}
			seen[p.Node] = true
			if p.Dataset == k.Dataset {
				if err = inv.observe(p.Node); err != nil {
					return err
				}
			}
		}
		offset += int64(len(docs))
	}
	stale, err := inv.staleIDs()
	if err != nil {
		return err
	}
	after, err := c.count(ctx)
	if err != nil {
		return err
	}
	if after != total {
		return domain.ErrVectorStore
	}
	return c.remove(ctx, stale)
}

func (c *tencentIndex) search(ctx context.Context, search *pb.SearchCond) ([]*pb.Document, error) {
	req := &pb.SearchRequest{Database: c.db, Collection: c.table, ReadConsistency: "eventualConsistency", Search: search}
	var resp *pb.SearchResponse
	var err error
	if len(search.Sparse) > 0 {
		resp, err = c.HybridSearch(ctx, req)
	} else {
		resp, err = c.Search(ctx, req)
	}
	if err = tcCheck(ctx, resp, err); err != nil {
		return nil, err
	}
	if len(resp.Results) == 0 {
		return nil, nil
	}
	if len(resp.Results) != 1 || resp.Results[0] == nil || len(resp.Results[0].Documents) > int(search.Limit) {
		return nil, domain.ErrVectorStore
	}
	return resp.Results[0].Documents, nil
}

func (v Tencent) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if len(q.Vector) == 0 && v.Sparse == nil {
		return nil, nil
	}
	if q.Limit <= 0 || q.Limit > math.MaxUint32 {
		return nil, domain.ErrVectorStore
	}
	c, err := v.open(k)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.conn.Close() }()
	if has, err := c.describe(ctx); err != nil || !has {
		return nil, err
	}
	req := &pb.SearchCond{Limit: uint32(q.Limit)}
	if !c.legacy {
		req.Filter = `metadata.dataset_id in ("` + k.Dataset + `")`
		if len(q.Documents) > 0 {
			for _, id := range q.Documents {
				if !collectionName.MatchString(id) {
					return nil, domain.ErrVectorStore
				}
			}
			req.Filter += ` and metadata.document_id in ("` + strings.Join(q.Documents, `","`) + `")`
		}
	}
	if len(q.Vector) > 0 {
		if len(q.Vector) != c.dim {
			return nil, domain.ErrVectorStore
		}
		req.Vectors = []*pb.VectorArray{{Vector: tcDense(q.Vector)}}
		req.Params = &pb.SearchParams{Ef: 10}
	} else {
		if !c.hybrid {
			return nil, nil
		}
		model, err := v.Sparse()
		if err != nil {
			return nil, domain.ErrVectorRoute
		}
		terms := tcSparse(model, q.Text, true)
		if len(terms) == 0 {
			return nil, nil
		}
		req.Ann = []*pb.AnnData{{FieldName: "vector", Data: []*pb.VectorArray{{Vector: make([]float32, c.dim)}}}}
		req.Sparse = []*pb.SparseData{{FieldName: "sparse_vector", Data: []*pb.SparseVectorArray{{SpVector: terms}}}}
		req.RerankParams = &pb.RerankParams{Method: "weighted", Weights: map[string]float32{"vector": 0, "sparse_vector": 1}}
	}
	for {
		docs, err := c.search(ctx, req)
		if err != nil {
			return nil, err
		}
		out := make([]domain.Point, 0, len(docs))
		for _, doc := range docs {
			p, err := tcPoint(doc)
			if err != nil {
				return nil, err
			}
			if p.Dataset != k.Dataset || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
				if !c.legacy {
					return nil, domain.ErrVectorStore
				}
				continue
			}
			if p.Score >= q.Threshold {
				out = append(out, p)
			}
			if len(out) == q.Limit {
				return out, nil
			}
		}
		if !c.legacy || len(docs) < int(req.Limit) {
			return out, nil
		}
		// Older string columns cannot push document restrictions down. Retry
		// with more candidates until all requested hits or the end are visible.
		if req.Limit > math.MaxUint32/2 {
			return nil, domain.ErrVectorStore
		}
		req.Limit *= 2
	}
}
