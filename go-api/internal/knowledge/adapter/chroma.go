package adapter

import (
	"context"
	"encoding/base64"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Chroma 0.5.20 uses the v2 HTTP API. The Chroma tenant and database
// identify the deployment. Dataset isolation is carried in point metadata.
type Chroma struct {
	Host, Tenant, Database, AuthProvider string
	Port                                 int
	Credentials                          string `json:"-"`
}

type chromaCollection struct {
	vectorHTTP
	path, dataset string
}

func (v Chroma) open(ctx context.Context, k domain.Index) (chromaCollection, error) {
	var bad chromaCollection
	if k.Backend != "chroma" || k.Dataset == "" || k.Tenant == "" || !collectionName.MatchString(k.Collection) || v.Host == "" || strings.ContainsAny(v.Host, "/@?#") || v.Port < 1 || v.Port > 65535 {
		return bad, domain.ErrVectorRoute
	}
	ep := domain.VectorEndpoint{URL: "http://" + net.JoinHostPort(v.Host, strconv.Itoa(v.Port))}
	if v.AuthProvider != "" && v.Credentials == "" {
		return bad, domain.ErrVectorRoute
	}
	switch v.AuthProvider {
	case "":
	case "chromadb.auth.token_authn.TokenAuthClientProvider", "chromadb.auth.token_authn.TokenAuthenticationServerProvider":
		ep.Key = "Bearer " + v.Credentials
	case "chromadb.auth.basic_authn.BasicAuthClientProvider":
		ep.Key = "Basic " + base64.StdEncoding.EncodeToString([]byte(v.Credentials))
	default:
		return bad, domain.ErrVectorRoute
	}
	h, err := newVectorHTTP(ep, "Authorization", 30*time.Second)
	if err != nil {
		return bad, err
	}
	tenant, db := v.Tenant, v.Database
	if tenant == "" {
		tenant = "default_tenant"
	}
	if db == "" {
		db = "default_database"
	}
	if tenant == "." || tenant == ".." || db == "." || db == ".." {
		return bad, domain.ErrVectorRoute
	}
	path := "/api/v2/tenants/" + url.PathEscape(tenant) + "/databases/" + url.PathEscape(db) + "/collections"
	name := strings.ToLower(k.Collection)
	var info struct{ ID, Name, Tenant, Database string }
	if err = h.request(ctx, "POST", path, fields{"name": name, "get_or_create": true}, &info); err != nil {
		return bad, err
	}
	if uuid.Validate(info.ID) != nil || info.Name != name || info.Tenant != tenant || info.Database != db {
		return bad, domain.ErrVectorRoute
	}
	return chromaCollection{h, path + "/" + info.ID, k.Dataset}, nil
}

func (c chromaCollection) where(documents []string) fields {
	owner := fields{"dataset_id": c.dataset}
	if len(documents) == 0 {
		return owner
	}
	return fields{"$and": []fields{owner, {"document_id": fields{"$in": documents}}}}
}

func (v Chroma) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	// The release does not expose a full-text scorer for Chroma.
	if len(q.Vector) == 0 {
		return nil, nil
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return nil, err
	}
	req := fields{"query_embeddings": [][]float64{q.Vector}, "n_results": q.Limit, "where": c.where(q.Documents), "include": []string{"metadatas", "documents", "distances"}}
	var result struct {
		IDs       [][]string
		Metadatas [][]domain.VectorMetadata
		Documents [][]string
		Distances [][]*float64
	}
	if err = c.request(ctx, "POST", c.path+"/query", req, &result); err != nil {
		return nil, err
	}
	if len(result.IDs) != 1 || len(result.Metadatas) != 1 || len(result.Documents) != 1 || len(result.Distances) != 1 {
		return nil, domain.ErrVectorStore
	}
	n := len(result.IDs[0])
	if len(result.Metadatas[0]) != n || len(result.Documents[0]) != n || len(result.Distances[0]) != n {
		return nil, domain.ErrVectorStore
	}
	out := make([]domain.Point, 0, n)
	for i, id := range result.IDs[0] {
		m := result.Metadatas[0][i]
		if result.Distances[0][i] == nil {
			return nil, domain.ErrVectorStore
		}
		score := 1 - *result.Distances[0][i]
		if m.Dataset != k.Dataset || id == "" || m.Node != id || m.Document == "" || len(q.Documents) > 0 && !slices.Contains(q.Documents, m.Document) || score < q.Threshold {
			continue
		}
		out = append(out, domain.Point{VectorMetadata: m, Content: result.Documents[0][i], Score: score})
	}
	return out, nil
}

func (c chromaCollection) get(ctx context.Context, req fields) ([]string, error) {
	req["include"] = []string{"metadatas"}
	var reply struct {
		IDs       []string
		Metadatas []domain.VectorMetadata
	}
	if err := c.request(ctx, "POST", c.path+"/get", req, &reply); err != nil {
		return nil, err
	}
	if reply.IDs == nil || len(reply.IDs) != len(reply.Metadatas) {
		return nil, domain.ErrVectorStore
	}
	for i, m := range reply.Metadatas {
		if m.Dataset != c.dataset || m.Node == "" || m.Node != reply.IDs[i] {
			return nil, domain.ErrVectorRoute
		}
	}
	return reply.IDs, nil
}

func (v Chroma) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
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
	for start := 0; start < len(ids); start += 128 {
		end := min(len(ids), start+128)
		// IDs are unique across the collection. Read without a dataset filter
		// to detect a collision before replacing a legacy record.
		if _, err = c.get(ctx, fields{"ids": ids[start:end]}); err != nil {
			return err
		}
		var documents []string
		var vectors [][]float64
		var metadatas []domain.VectorMetadata
		for _, p := range points[start:end] {
			documents = append(documents, p.Content)
			vectors = append(vectors, p.Vector)
			metadatas = append(metadatas, p.VectorMetadata)
		}
		payload := fields{"ids": ids[start:end], "documents": documents, "metadatas": metadatas, "embeddings": vectors}
		if err = c.request(ctx, "POST", c.path+"/upsert", payload, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c chromaCollection) remove(ctx context.Context, ids []string) error {
	for batch := range slices.Chunk(ids, 256) {
		if err := c.request(ctx, "POST", c.path+"/delete", fields{"ids": batch, "where": c.where(nil)}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (v Chroma) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	return c.remove(ctx, ids)
}

func (v Chroma) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v Chroma) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	c, err := v.open(ctx, k)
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
	var stale []string
	for offset := 0; ; offset += 256 {
		ids, err := c.get(ctx, fields{"where": c.where(nil), "limit": 256, "offset": offset})
		if err != nil {
			return err
		}
		for _, id := range ids {
			if wanted, ok := expected[id]; !ok {
				stale = append(stale, id)
			} else if !wanted {
				return domain.ErrVectorStore
			}
			expected[id] = false
		}
		if len(ids) < 256 {
			break
		}
	}
	for _, missing := range expected {
		if missing {
			return domain.ErrVectorStore
		}
	}
	return c.remove(ctx, stale)
}
