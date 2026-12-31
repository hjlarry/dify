package interop

import (
	"errors"
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"testing"
)

func TestStoredPGVector(t *testing.T) {
	c := pgtest.Open(t)
	ctx := t.Context()
	pgtest.Exec(t, c, `CREATE EXTENSION vector;
 CREATE TABLE embedding_LegacyCollection (id uuid primary key, text text not null, meta jsonb not null, embedding vector(2) not null) USING heap;`)
	pgtest.Exec(t, c, `INSERT INTO embedding_legacycollection VALUES($1::text::uuid,'old format',jsonb_build_object('doc_id',$1::text,'dataset_id',$2::text,'document_id',$2::text),'[1,0]')`, node, original)
	cfg := c.Config().ConnConfig
	store := &adapter.PGVector{VectorDatabase: adapter.VectorDatabase{Host: cfg.Host, Port: int(cfg.Port), User: cfg.User, Database: cfg.Database, Password: "p#?&/", Min: 1, Max: 3}}
	defer store.Close()
	k := domain.Index{Tenant: "local", Backend: "pgvector", Collection: "LegacyCollection", Dataset: original}
	exerciseStore(t, store, k)
	var retained int
	if err := c.QueryRow(ctx, "SELECT count(*) FROM embedding_rebuiltcollection WHERE text='current' AND meta->>'dataset_id'=$1", original).Scan(&retained); err != nil || retained != 257 {
		t.Fatal(retained, err)
	}
	if err := c.QueryRow(ctx, "SELECT count(*) FROM embedding_rebuiltcollection").Scan(&retained); err != nil || retained != 257 {
		t.Fatal(retained, err)
	}
	k.Dataset = other
	if err := store.Delete(ctx, k, []string{node}); err != nil {
		t.Fatal(err)
	}
	q := domain.VectorQuery{Text: "Dify", Limit: 5}
	if found, e := store.Search(ctx, k, q); e != nil || len(found) != 0 {
		t.Fatal(found, e)
	}
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: secondary, Dataset: other, Document: other}, Vector: []float64{0, 1}, Content: "Dify"}
	r := p
	r.Node = node
	if err := store.Upsert(ctx, k, []domain.Point{p, r}); !errors.Is(err, domain.ErrVectorStore) {
		t.Fatal("cross-dataset collision", err)
	}
	if found, e := store.Search(ctx, k, q); e != nil || len(found) != 0 {
		t.Fatal("transaction did not roll back", found, e)
	}
	k.Dataset = original
	if found, e := store.Search(ctx, k, q); e != nil || len(found) != 1 || found[0].Content != "Dify workflow" {
		t.Fatal("foreign write", found, e)
	}
	k.Collection = "Empty"
	if err := store.Delete(ctx, k, []string{node}); err != nil {
		t.Fatal(err)
	}
	k.Collection = "a; drop table embedding_legacycollection"
	if _, e := store.Search(ctx, k, q); !errors.Is(e, domain.ErrVectorRoute) {
		t.Fatal("unsafe collection", e)
	}
}

func TestInitializePGVector(t *testing.T) {
	c := pgtest.Open(t)
	ctx := t.Context()
	cfg := c.Config().ConnConfig
	store := &adapter.PGVector{VectorDatabase: adapter.VectorDatabase{Host: cfg.Host, Port: int(cfg.Port), User: cfg.User, Database: cfg.Database, Password: "isolated", Min: 1, Max: 5}}
	defer store.Close()
	k := domain.Index{Tenant: "local", Backend: "pgvector", Collection: "NewCollection", Dataset: original}
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: original, Document: original}, Vector: make([]float64, 2001), Content: "Dify"}
	p.Vector[5] = 1
	done := make(chan error, 5)
	for range 5 {
		go func() { done <- store.Upsert(ctx, k, []domain.Point{p}) }()
	}
	for range 5 {
		if e := <-done; e != nil {
			t.Error(e)
		}
	}
	var n int
	if err := c.QueryRow(ctx, "SELECT count(*) FROM pg_indexes WHERE tablename='embedding_newcollection' AND indexname LIKE 'embedding_cosine_v1_idx_%'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if found, e := store.Search(ctx, k, domain.VectorQuery{Vector: p.Vector, Limit: 3}); e != nil || len(found) != 1 || found[0].Score < 0.999 {
		t.Fatal(found, e)
	}
	p.Vector = p.Vector[:5]
	if err := store.Upsert(ctx, k, []domain.Point{p}); err == nil {
		t.Fatal("incompatible dimension accepted")
	}
	p.Vector = p.Vector[:2001]
	if found, e := store.Search(ctx, k, domain.VectorQuery{Vector: p.Vector, Limit: 3}); e != nil || len(found) != 1 || found[0].Score < 0.999 {
		t.Fatal(found, e)
	}
}
