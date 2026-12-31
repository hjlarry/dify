package adapter

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/couchbase/gocb/v2"
	"github.com/couchbase/gocb/v2/search"
	"github.com/couchbase/gocb/v2/vector"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Couchbase struct {
	ConnectionString, User, Password, Bucket, Scope string
	mu                                              sync.Mutex
	cluster                                         *gocb.Cluster
	latest                                          map[uint64]gocb.MutationToken
}

func (v *Couchbase) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cluster != nil {
		_ = v.cluster.Close(nil)
		v.cluster = nil
		v.latest = nil
	}
}

// Range scans read persisted snapshots. Keep only the latest mutation
// per bucket partition so scans can wait for this process's writes.
func (v *Couchbase) record(r *gocb.MutationResult) {
	if r == nil || r.MutationToken() == nil {
		return
	}
	token := *r.MutationToken()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.latest == nil {
		v.latest = make(map[uint64]gocb.MutationToken)
	}
	id := token.PartitionID()
	if prev, ok := v.latest[id]; !ok || prev.PartitionUUID() != token.PartitionUUID() || prev.SequenceNumber() < token.SequenceNumber() {
		v.latest[id] = token
	}
}

func (v *Couchbase) snapshot() *gocb.MutationState {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.latest) == 0 {
		return nil
	}
	state := gocb.NewMutationState()
	for _, t := range v.latest {
		state.Add(t)
	}
	return state
}

type couchTable struct {
	owner         *Couchbase
	bucket        *gocb.Bucket
	scope         *gocb.Scope
	collection    *gocb.Collection
	dataset, name string
}

func (v *Couchbase) open(ctx context.Context, k domain.Index) (couchTable, error) {
	if k.Backend != "couchbase" || k.Tenant == "" || k.Dataset == "" || !collectionName.MatchString(k.Collection) || v.Bucket == "" || v.Scope == "" || v.ConnectionString == "" || v.User == "" || v.Password == "" {
		return couchTable{}, domain.ErrVectorRoute
	}
	if ctx.Err() != nil {
		return couchTable{}, ctx.Err()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cluster == nil {
		cluster, e := gocb.Connect(v.ConnectionString, gocb.ClusterOptions{Authenticator: gocb.PasswordAuthenticator{Username: v.User, Password: v.Password}, AppTelemetryConfig: gocb.AppTelemetryConfig{Disabled: true}})
		if e != nil {
			return couchTable{}, vectorDBError(ctx, e)
		}
		v.cluster = cluster
	}
	b := v.cluster.Bucket(v.Bucket)
	s := b.Scope(v.Scope)
	return couchTable{v, b, s, s.Collection(k.Collection), k.Dataset, k.Collection}, nil
}

func (c couchTable) exists(ctx context.Context) (bool, error) {
	scopes, e := c.bucket.CollectionsV2().GetAllScopes(&gocb.GetAllScopesOptions{Context: ctx})
	if e != nil {
		return false, vectorDBError(ctx, e)
	}
	for _, s := range scopes {
		if s.Name == c.scope.Name() {
			return slices.ContainsFunc(s.Collections, func(col gocb.CollectionSpec) bool { return col.Name == c.name }), nil
		}
	}
	return false, domain.ErrVectorRoute
}

func (c couchTable) searchIndex(dim int) gocb.SearchIndex {
	props := fields{
		"embedding": fields{"dynamic": false, "enabled": true, "fields": []fields{{"dims": dim, "index": true, "name": "embedding", "similarity": "dot_product", "type": "vector", "vector_index_optimized_for": "recall"}}},
		"metadata":  fields{"enabled": true, "dynamic": true},
		"text":      fields{"enabled": true, "dynamic": false, "fields": []fields{{"name": "text", "index": true, "store": true, "type": "text"}}},
	}
	mapping := fields{
		"default_analyzer": "standard", "default_datetime_parser": "dateTimeOptional", "default_field": "_all", "default_type": "_default", "type_field": "_type",
		"docvalues_dynamic": false, "index_dynamic": true, "store_dynamic": true,
		// Enabling the default mapping pulls in _default._default as well.
		// Scoped indexes may only reference the requested scope.
		"default_mapping": fields{"dynamic": false, "enabled": false},
		"types":           fields{c.scope.Name() + "." + c.name: fields{"dynamic": true, "enabled": true, "properties": props}},
	}
	return gocb.SearchIndex{Name: c.name + "_search", Type: "fulltext-index", SourceName: c.bucket.Name(), SourceType: "gocbcore", Params: map[string]any{
		"doc_config": fields{"mode": "scope.collection.type_field", "type_field": "type", "docid_prefix_delim": "", "docid_regexp": ""},
		"mapping":    mapping, "store": fields{"indexType": "scorch", "segmentVersion": 16},
	}}
}

// A KV write can succeed even when FTS silently excludes its vector.
func couchIndexShape(index *gocb.SearchIndex, key string, dim int) error {
	if index == nil {
		return domain.ErrVectorStore
	}
	m := index.Params
	for _, key := range []string{"mapping", "types", key, "properties", "embedding"} {
		m = domain.Child(m[key])
	}
	list, _ := m["fields"].([]any)
	for _, raw := range list {
		f := domain.Child(raw)
		if f["name"] == "embedding" && f["type"] == "vector" && f["index"] == true && f["dims"] == float64(dim) {
			return nil
		}
	}
	return domain.ErrVectorStore
}

func (c couchTable) ensure(ctx context.Context, dim int) error {
	ok, e := c.exists(ctx)
	if e != nil {
		return e
	}
	if !ok {
		e = c.bucket.CollectionsV2().CreateCollection(c.scope.Name(), c.name, nil, &gocb.CreateCollectionOptions{Context: ctx})
		if e != nil && !errors.Is(e, gocb.ErrCollectionExists) {
			return vectorDBError(ctx, e)
		}
	}
	mgr := c.scope.SearchIndexes()
	idx, e := mgr.GetIndex(c.name+"_search", &gocb.GetSearchIndexOptions{Context: ctx})
	if e == nil {
		return couchIndexShape(idx, c.scope.Name()+"."+c.name, dim)
	}
	if !errors.Is(e, gocb.ErrIndexNotFound) {
		return vectorDBError(ctx, e)
	}
	// A new collection can take a short time to reach the search service.
	index := c.searchIndex(dim)
	for i := 0; ; i++ {
		e = mgr.UpsertIndex(index, &gocb.UpsertSearchIndexOptions{Context: ctx})
		if e == nil {
			return nil
		}
		if errors.Is(e, gocb.ErrIndexExists) {
			idx, e = mgr.GetIndex(index.Name, &gocb.GetSearchIndexOptions{Context: ctx})
			if e != nil {
				return vectorDBError(ctx, e)
			}
			return couchIndexShape(idx, c.scope.Name()+"."+c.name, dim)
		}
		if i >= 5 || (!errors.Is(e, gocb.ErrCollectionNotFound) && !strings.Contains(e.Error(), "doesn't belong to scope:")) {
			return vectorDBError(ctx, e)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond << i):
		}
	}
}

type couchValue struct {
	Content   string                `json:"text"`
	Embedding []float64             `json:"embedding"`
	Metadata  domain.VectorMetadata `json:"metadata"`
}

func (c couchTable) get(ctx context.Context, id string) (couchValue, gocb.Cas, error) {
	r, err := c.collection.Get(id, &gocb.GetOptions{Context: ctx})
	if errors.Is(err, gocb.ErrDocumentNotFound) {
		return couchValue{}, 0, nil
	}
	if err != nil {
		return couchValue{}, 0, vectorDBError(ctx, err)
	}
	var d couchValue
	if r.Content(&d) != nil || d.Metadata.Node != id || d.Metadata.Dataset == "" || d.Metadata.Document == "" {
		return couchValue{}, 0, domain.ErrVectorStore
	}
	return d, r.Cas(), nil
}

func (v *Couchbase) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	if _, e := vectorPointIDs(k.Dataset, points); e != nil {
		return e
	}
	c, e := v.open(ctx, k)
	if e != nil {
		return e
	}
	if e = c.ensure(ctx, len(points[0].Vector)); e != nil {
		return e
	}
	for _, p := range points {
		old, cas, e := c.get(ctx, p.Node)
		if e != nil {
			return e
		}
		doc := couchValue{p.Content, p.Vector, p.VectorMetadata}
		var result *gocb.MutationResult
		if cas == 0 {
			result, e = c.collection.Insert(p.Node, doc, &gocb.InsertOptions{Context: ctx})
		} else {
			if old.Metadata.Dataset != c.dataset {
				return domain.ErrVectorStore
			}
			result, e = c.collection.Replace(p.Node, doc, &gocb.ReplaceOptions{Context: ctx, Cas: cas})
		}
		if e != nil {
			return vectorDBError(ctx, e)
		}
		v.record(result)
	}
	return nil
}

func (c couchTable) remove(ctx context.Context, id string, cas gocb.Cas) error {
	result, err := c.collection.Remove(id, &gocb.RemoveOptions{Context: ctx, Cas: cas})
	if errors.Is(err, gocb.ErrDocumentNotFound) {
		return nil
	}
	if err == nil {
		c.owner.record(result)
	}
	return vectorDBError(ctx, err)
}

func (v *Couchbase) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, e := v.open(ctx, k)
	if e != nil {
		return e
	}
	if exists, err := c.exists(ctx); err != nil || !exists {
		return err
	}
	for _, id := range ids {
		d, cas, err := c.get(ctx, id)
		if err != nil {
			return err
		}
		if cas != 0 && d.Metadata.Dataset == k.Dataset {
			if err = c.remove(ctx, id, cas); err != nil {
				return err
			}
		}
	}
	return nil
}

func (v *Couchbase) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v *Couchbase) VerifyAndPrune(ctx context.Context, k domain.Index, ids []string) error {
	c, e := v.open(ctx, k)
	if e != nil {
		return e
	}
	if len(ids) == 0 {
		if ok, err := c.exists(ctx); err != nil || !ok {
			return err
		}
	}
	inv, e := newVectorInventory(ids)
	if e != nil {
		return e
	}
	// FTS indexes converge asynchronously. Read keys and document versions
	// directly so an indexing delay cannot hide a live segment or a stale row.
	scan, e := c.collection.Scan(gocb.RangeScan{}, &gocb.ScanOptions{Context: ctx, Timeout: 2 * time.Minute, Concurrency: 8, ConsistentWith: v.snapshot()})
	if e != nil {
		return vectorDBError(ctx, e)
	}
	defer func() { _ = scan.Close() }()
	versions := make(map[string]gocb.Cas)
	for item := scan.Next(); item != nil; item = scan.Next() {
		var d couchValue
		if item.Content(&d) != nil || d.Metadata.Dataset == "" {
			return domain.ErrVectorStore
		}
		if d.Metadata.Dataset != c.dataset {
			continue
		}
		if d.Metadata.Node != item.ID() || d.Metadata.Document == "" || item.Cas() == 0 {
			return domain.ErrVectorStore
		}
		if !inv.remaining[item.ID()] {
			versions[item.ID()] = item.Cas()
		}
		if err := inv.observe(item.ID()); err != nil {
			return err
		}
	}
	if err := scan.Err(); err != nil {
		return vectorDBError(ctx, err)
	}
	stale, e := inv.staleIDs()
	if e != nil {
		return e
	}
	for _, id := range stale {
		if err := c.remove(ctx, id, versions[id]); err != nil {
			return err
		}
	}
	return nil
}

func couchFilter(dataset string, documents []string) search.Query {
	match := func(field, s string) search.Query {
		return search.NewMatchQuery(s).Field("metadata." + field).Operator(search.MatchOperatorAnd)
	}
	own := match("dataset_id", dataset)
	if len(documents) == 0 {
		return own
	}
	allowed := make([]search.Query, len(documents))
	for i, id := range documents {
		allowed[i] = match("document_id", id)
	}
	return search.NewConjunctionQuery(own, search.NewDisjunctionQuery(allowed...))
}

func (c couchTable) request(q domain.VectorQuery) (gocb.SearchRequest, error) {
	filter := couchFilter(c.dataset, q.Documents)
	if len(q.Vector) == 0 {
		return gocb.SearchRequest{SearchQuery: search.NewConjunctionQuery(search.NewQueryStringQuery("text:"+q.Text), filter)}, nil
	}
	values := make([]float32, len(q.Vector))
	for i, x := range q.Vector {
		if math.IsNaN(x) || math.Abs(x) > math.MaxFloat32 {
			return gocb.SearchRequest{}, domain.ErrEmbedding
		}
		values[i] = float32(x)
	}
	knn := vector.NewQuery("embedding", values).NumCandidates(uint32(q.Limit)).Prefilter(filter)
	return gocb.SearchRequest{VectorSearch: vector.NewSearch([]*vector.Query{knn}, nil)}, nil
}

func (v *Couchbase) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 || len(q.Vector) == 0 && strings.TrimSpace(q.Text) == "" {
		return nil, nil
	}
	if uint64(q.Limit) > math.MaxUint32 {
		return nil, domain.ErrVectorRoute
	}
	c, e := v.open(ctx, k)
	if e != nil {
		return nil, e
	}
	req, e := c.request(q)
	if e != nil {
		return nil, e
	}
	res, e := c.scope.Search(c.name+"_search", req, &gocb.SearchOptions{Context: ctx, Limit: uint32(q.Limit), Collections: []string{c.name}})
	if e != nil {
		return nil, vectorDBError(ctx, e)
	}
	defer func() { _ = res.Close() }()
	var out []domain.Point
	for res.Next() {
		hit := res.Row()
		if hit.Score < q.Threshold {
			continue
		}
		// UUID fields in older dynamic mappings are analyzed. Recheck exact
		// ownership with the current KV value before returning any search hit.
		d, cas, err := c.get(ctx, hit.ID)
		if err != nil {
			return nil, err
		}
		if cas == 0 || d.Metadata.Dataset != c.dataset || len(q.Documents) > 0 && !slices.Contains(q.Documents, d.Metadata.Document) {
			continue
		}
		out = append(out, domain.Point{VectorMetadata: d.Metadata, Content: d.Content, Score: hit.Score})
	}
	if err := res.Err(); err != nil {
		return nil, vectorDBError(ctx, err)
	}
	meta, e := res.MetaData()
	if e != nil || meta == nil || len(meta.Errors) > 0 || meta.Metrics.ErrorPartitionCount > 0 {
		return nil, domain.ErrVectorStore
	}
	return out, nil
}
