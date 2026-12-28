package knowledge_test

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type collections map[string]*vectorFixture

func (c collections) get(k domain.Index) *vectorFixture {
	if c[k.Collection] == nil {
		c[k.Collection] = &vectorFixture{rows: map[string]domain.Point{}}
	}
	return c[k.Collection]
}
func (c collections) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	return c.get(k).Upsert(ctx, k, points)
}
func (c collections) Delete(ctx context.Context, k domain.Index, ids []string) error {
	return c.get(k).Delete(ctx, k, ids)
}
func (c collections) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	return c.get(k).Search(ctx, k, q)
}

type changeModel struct{ testEmbedding }

func (m changeModel) Resolve(ctx context.Context, a provider.Scope, t provider.Target) (provider.Model, error) {
	v, e := m.testEmbedding.Resolve(ctx, a, t)
	if t.Model == "second" {
		v.Name = t.Model
	}
	return v, e
}

func TestRebuildEditedSegments(t *testing.T) {
	for _, backend := range []string{"pgvector", "qdrant"} {
		t.Run(backend, func(t *testing.T) {
			t.Setenv("VECTOR_STORE", backend)
			t.Setenv("KEYWORD_DATA_SOURCE_TYPE", "database")
			c := setup(t)
			key, ctx := c.key(), t.Context()
			ds := c.economy(key, "change")
			doc := c.createText(key, ds, "test", "original", nil)
			c.ingest()
			c.refresh()
			id := c.expectText(key, ds, "original", "original")
			c.call(key, "POST", "/"+ds+"/documents/"+doc+"/segments/"+id, object{"segment": object{"content": "handwritten"}}, 200)
			c.refresh()
			c.expectText(key, ds, "handwritten", "handwritten")
			stores := collections{}
			c.svc.Vectors = map[string]domain.VectorStore{backend: stores}
			c.svc.Models = changeModel{}
			c.svc.Embedding = &tinyVectors{}
			patch := func(name string) domain.Index {
				t.Helper()
				change := object{"indexing_technique": "economy"}
				if name != "" {
					change = object{"indexing_technique": "high_quality", "embedding_model_provider": "test", "embedding_model": name}
				}
				c.call(key, "PATCH", "/"+ds, change, 200)
				k, err := c.svc.Store.Index(ctx, c.Tenant, ds)
				if err != nil || k.Model != name || k.Pinned != (name != "") {
					t.Fatal(k, err)
				}
				return k
			}
			first := patch("tiny")
			j := c.claim("refresh")
			if first.Backend != backend || j.Details["rebuild"] != true || c.readSource(j).Status != "indexing" {
				t.Fatal(first, j)
			}
			if err := c.svc.Refresh(ctx, j); err != nil {
				t.Fatal(err)
			}
			check := func() {
				t.Helper()
				if c.expectText(key, ds, "handwritten", "handwritten") != id {
					t.Fatal("segment replaced")
				}
			}
			check()
			old := stores.get(first)
			if len(old.rows) != 1 {
				t.Fatal(old.rows)
			}
			second := patch("second")
			if second.Collection == first.Collection {
				t.Fatal("reused incompatible collection")
			}
			j = c.claim("refresh")
			next := stores.get(second)
			next.fail = true
			if err := c.svc.Refresh(ctx, j); !errors.Is(err, domain.ErrVectorStore) || len(old.rows) != 1 {
				t.Fatal(err, old.rows)
			}
			next.fail = false
			c.expire(j)
			c.refresh()
			if len(old.rows) != 0 || len(next.rows) != 1 {
				t.Fatal(old.rows, next.rows)
			}
			check()
			patch("")
			c.refresh()
			if len(next.rows) != 0 {
				t.Fatal("stale", next.rows)
			}
			check()
			c.expectText(key, ds, "original", "")
		})
	}
}
