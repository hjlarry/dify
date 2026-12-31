package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/utils"
	gpdb "github.com/alibabacloud-go/gpdb-20160503/v5/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type AnalyticCloud struct {
	Region, Instance, Namespace, Account          string
	KeyID, KeySecret, Password, NamespacePassword string `json:"-"`
	Transport                                     http.RoundTripper
}

// The generated client accepts a transport but no context. Give each
// operation its own SDK client while sharing the HTTP transport.
type analyticRPC struct {
	AnalyticCloud
	ctx            context.Context
	client         *gpdb.Client
	table, dataset string
	status         int
}

func (c *analyticRPC) Call(req *http.Request, _ *http.Transport) (*http.Response, error) {
	c.status = 0
	client := http.Client{Transport: c.Transport, Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req.WithContext(c.ctx))
	if resp != nil {
		c.status = resp.StatusCode
	}
	return resp, err
}

func (v AnalyticCloud) open(ctx context.Context, k domain.Index) (*analyticRPC, error) {
	if k.Tenant == "" || k.Backend != "analyticdb" || !collectionName.MatchString(k.Collection) || !collectionName.MatchString(k.Dataset) || v.Account == "" || v.Password == "" || v.KeyID == "" || v.KeySecret == "" || v.Namespace == "" || v.NamespacePassword == "" || v.Instance == "" || !collectionName.MatchString(v.Region) {
		return nil, domain.ErrVectorRoute
	}
	c := &analyticRPC{AnalyticCloud: v, ctx: ctx, table: strings.ToLower(k.Collection), dataset: k.Dataset}
	client, err := gpdb.NewClient(&openapi.Config{AccessKeyId: &c.KeyID, AccessKeySecret: &c.KeySecret, RegionId: &c.Region, UserAgent: dara.String("dify"), HttpClient: c})
	if err != nil {
		return nil, domain.ErrVectorRoute
	}
	c.client = client
	return c, ctx.Err()
}

func (c *analyticRPC) failure() error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if c.status == http.StatusNotFound {
		return errNoCollection
	}
	// SDK errors may contain request parameters, including namespace credentials.
	return domain.ErrVectorStore
}
func analyticOK(status *string) bool { return status != nil && strings.EqualFold(*status, "success") }

func (c *analyticRPC) ensure(dim int) error {
	desc, err := c.client.DescribeCollection(&gpdb.DescribeCollectionRequest{DBInstanceId: &c.Instance, RegionId: &c.Region, Namespace: &c.Namespace, NamespacePassword: &c.NamespacePassword, Collection: &c.table})
	if err == nil && desc != nil && desc.Body != nil && analyticOK(desc.Body.Status) {
		return nil
	}
	if c.status != http.StatusNotFound {
		return c.failure()
	}
	init, err := c.client.InitVectorDatabase(&gpdb.InitVectorDatabaseRequest{DBInstanceId: &c.Instance, RegionId: &c.Region, ManagerAccount: &c.Account, ManagerAccountPassword: &c.Password})
	if err != nil || init == nil || init.Body == nil || !analyticOK(init.Body.Status) {
		return c.failure()
	}
	ns, err := c.client.DescribeNamespace(&gpdb.DescribeNamespaceRequest{DBInstanceId: &c.Instance, RegionId: &c.Region, Namespace: &c.Namespace, ManagerAccount: &c.Account, ManagerAccountPassword: &c.Password})
	if err != nil || ns == nil || ns.Body == nil || !analyticOK(ns.Body.Status) {
		if c.status != http.StatusNotFound {
			return c.failure()
		}
		created, e := c.client.CreateNamespace(&gpdb.CreateNamespaceRequest{DBInstanceId: &c.Instance, RegionId: &c.Region, Namespace: &c.Namespace, ManagerAccount: &c.Account, ManagerAccountPassword: &c.Password, NamespacePassword: &c.NamespacePassword})
		if e != nil || created == nil || created.Body == nil || !analyticOK(created.Body.Status) {
			return c.failure()
		}
	}
	out, err := c.client.CreateCollection(&gpdb.CreateCollectionRequest{DBInstanceId: &c.Instance, RegionId: &c.Region, ManagerAccount: &c.Account, ManagerAccountPassword: &c.Password, Namespace: &c.Namespace, Collection: &c.table, Dimension: dara.Int64(int64(dim)), Metrics: dara.String("cosine"), Metadata: dara.String(`{"ref_doc_id":"text","page_content":"text","metadata_":"jsonb"}`), FullTextRetrievalFields: dara.String("page_content")})
	if err != nil || out == nil || out.Body == nil || !analyticOK(out.Body.Status) {
		return c.failure()
	}
	return nil
}

func (c *analyticRPC) filter(field string, ids []string) (string, error) {
	expr := "metadata_->>'dataset_id' = '" + c.dataset + "'"
	if len(ids) == 0 {
		return expr, nil
	}
	for _, id := range ids {
		if !collectionName.MatchString(id) {
			return "", domain.ErrVectorRoute
		}
	}
	return expr + " AND " + field + " IN ('" + strings.Join(ids, "','") + "')", nil
}

type analyticMatch = gpdb.QueryCollectionDataResponseBodyMatchesMatch

func (c *analyticRPC) query(q domain.VectorQuery, filter string, offset int) (*gpdb.QueryCollectionDataResponseBody, error) {
	req := &gpdb.QueryCollectionDataRequest{DBInstanceId: &c.Instance, RegionId: &c.Region, Collection: &c.table, Namespace: &c.Namespace, NamespacePassword: &c.NamespacePassword, Metrics: dara.String("cosine"), Filter: &filter, TopK: dara.Int64(int64(q.Limit)), IncludeValues: dara.Bool(false)}
	switch {
	case len(q.Vector) > 0:
		req.Vector = analyticVector(q.Vector)
	case q.Text != "":
		req.Content = &q.Text
	default:
		if offset > math.MaxInt32 {
			return nil, domain.ErrVectorStore
		}
		req.Offset = dara.Int32(int32(offset))
		req.OrderBy = dara.String("id ASC")
	}
	out, err := c.client.QueryCollectionData(req)
	if err != nil || out == nil || out.Body == nil || !analyticOK(out.Body.Status) {
		return nil, c.failure()
	}
	if out.Body.Matches == nil || len(out.Body.Matches.Match) > q.Limit {
		return nil, domain.ErrVectorStore
	}
	return out.Body, nil
}

func analyticVector(vec []float64) []*float64 {
	values := make([]*float64, len(vec))
	for i := range vec {
		values[i] = &vec[i]
	}
	return values
}

func (c *analyticRPC) point(m *analyticMatch) (domain.Point, error) {
	var p domain.Point
	if m == nil || m.Id == nil || !collectionName.MatchString(*m.Id) || m.Metadata["metadata_"] == nil || m.Metadata["page_content"] == nil || m.Metadata["ref_doc_id"] == nil {
		return p, domain.ErrVectorStore
	}
	if json.Unmarshal([]byte(*m.Metadata["metadata_"]), &p.VectorMetadata) != nil || p.Dataset != c.dataset || p.Node != *m.Metadata["ref_doc_id"] || p.Document == "" || p.Node == "" {
		return p, domain.ErrVectorStore
	}
	p.Content = *m.Metadata["page_content"]
	return p, nil
}

func (v AnalyticCloud) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 || len(q.Vector) == 0 && q.Text == "" {
		return nil, nil
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return nil, err
	}
	filter, err := c.filter("metadata_->>'document_id'", q.Documents)
	if err != nil {
		return nil, err
	}
	body, err := c.query(q, filter, 0)
	if errors.Is(err, errNoCollection) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []domain.Point
	for _, m := range body.Matches.Match {
		p, e := c.point(m)
		if e != nil || m.Score == nil || *m.Score < q.Threshold || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
			continue
		}
		p.Score = *m.Score
		out = append(out, p)
	}
	slices.SortStableFunc(out, func(a, b domain.Point) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		return 0
	})
	return out, nil
}

// Metadata-only reads can page beyond the nearest-neighbor limit. Require
// stable ordering and a complete traversal before removing any old rows.
func (c *analyticRPC) scan(filter string) (map[string][]string, error) {
	const size = 100
	result := map[string][]string{}
	total, last := -1, ""
	for offset := 0; ; {
		body, err := c.query(domain.VectorQuery{Limit: size}, filter, offset)
		if err != nil {
			return nil, err
		}
		if body.Total != nil {
			if *body.Total < 0 || total >= 0 && total != int(*body.Total) {
				return nil, domain.ErrVectorStore
			}
			total = int(*body.Total)
		}
		matches := body.Matches.Match
		for _, m := range matches {
			p, e := c.point(m)
			if e != nil || *m.Id <= last {
				return nil, domain.ErrVectorStore
			}
			last = *m.Id
			result[p.Node] = append(result[p.Node], last)
		}
		offset += len(matches)
		if total >= 0 && (offset > total || offset < total && len(matches) == 0) {
			return nil, domain.ErrVectorStore
		}
		if offset == total || total < 0 && len(matches) < size {
			return result, nil
		}
	}
}

func (c *analyticRPC) remove(field string, ids []string) error {
	for batch := range slices.Chunk(ids, 64) {
		filter, err := c.filter(field, batch)
		if err != nil {
			return err
		}
		out, e := c.client.DeleteCollectionData(&gpdb.DeleteCollectionDataRequest{DBInstanceId: &c.Instance, RegionId: &c.Region, Collection: &c.table, Namespace: &c.Namespace, NamespacePassword: &c.NamespacePassword, CollectionDataFilter: &filter})
		if e != nil || out == nil || out.Body == nil || !analyticOK(out.Body.Status) {
			return c.failure()
		}
	}
	return nil
}

func (v AnalyticCloud) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if err = c.remove("ref_doc_id", ids); errors.Is(err, errNoCollection) {
		return nil
	}
	return err
}

func (v AnalyticCloud) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if _, err = c.filter("ref_doc_id", ids); err != nil {
		return err
	}
	if err = c.ensure(len(points[0].Vector)); err != nil {
		return vectorDBError(ctx, err)
	}
	for batch := range slices.Chunk(points, 64) {
		filter, err := c.filter("ref_doc_id", ids[:len(batch)])
		if err != nil {
			return err
		}
		ids = ids[len(batch):]
		existing, err := c.scan(filter)
		if err != nil {
			return vectorDBError(ctx, err)
		}
		rows := make([]*gpdb.UpsertCollectionDataRequestRows, 0, len(batch))
		var duplicates []string
		for _, p := range batch {
			raw, err := json.Marshal(p.VectorMetadata)
			if err != nil {
				return domain.ErrVectorStore
			}
			id := uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify:analyticdb:"+k.Dataset+":"+p.Node)).String()
			if prior := existing[p.Node]; len(prior) > 0 {
				id = prior[0]
				duplicates = append(duplicates, prior[1:]...)
			}
			rows = append(rows, &gpdb.UpsertCollectionDataRequestRows{Id: &id, Metadata: map[string]*string{"page_content": &p.Content, "ref_doc_id": &p.Node, "metadata_": dara.String(string(raw))}, Vector: analyticVector(p.Vector)})
		}
		out, err := c.client.UpsertCollectionData(&gpdb.UpsertCollectionDataRequest{DBInstanceId: &c.Instance, RegionId: &c.Region, Collection: &c.table, Namespace: &c.Namespace, NamespacePassword: &c.NamespacePassword, Rows: rows})
		if err != nil || out == nil || out.Body == nil || !analyticOK(out.Body.Status) {
			return vectorDBError(ctx, c.failure())
		}
		if err = c.remove("id", duplicates); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	return nil
}

func (v AnalyticCloud) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v AnalyticCloud) VerifyAndPrune(ctx context.Context, k domain.Index, ids []string) error {
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	filter, _ := c.filter("", nil)
	existing, err := c.scan(filter)
	if errors.Is(err, errNoCollection) && len(ids) == 0 {
		return nil
	}
	if err != nil {
		return vectorDBError(ctx, err)
	}
	for _, id := range ids {
		if len(existing[id]) != 1 {
			return domain.ErrVectorStore
		}
		delete(existing, id)
	}
	var stale []string
	for _, values := range existing {
		stale = append(stale, values...)
	}
	return vectorDBError(ctx, c.remove("id", stale))
}
