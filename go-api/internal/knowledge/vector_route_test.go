package knowledge_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (c *fixture) highQuality(key, name string) string {
	c.T.Helper()
	c.svc.Models = testEmbedding{}
	c.svc.TokenCounter = testEmbedding{}
	return c.call(key, "POST", "", object{"name": name, "indexing_technique": "high_quality", "embedding_model_provider": "test", "embedding_model": "tiny"}, 200)["id"].(string)
}

func TestStoredVectorRoute(t *testing.T) {
	t.Setenv("VECTOR_INDEX_NAME_PREFIX", "V")
	t.Setenv("VECTOR_STORE", "weaviate")
	t.Setenv("VECTOR_STORE_WHITELIST_ENABLE", "true")
	c := setup(t)
	ctx := t.Context()
	key := c.key()
	ds := c.highQuality(key, "routes")
	doc := c.createText(key, ds, "doc", "text", nil)
	db := c.Storage.PG
	store := c.svc.Store
	check := func(backend, collection string, pinned bool) domain.Index {
		t.Helper()
		k, err := store.Index(ctx, c.Tenant, ds)
		if err != nil || k.Backend != backend || k.Collection != collection || k.Pinned != pinned {
			t.Fatal(k, err)
		}
		return k
	}
	generated := "V_" + strings.ReplaceAll(ds, "-", "_") + "_Node"
	initial := check("weaviate", generated, false)
	pgtest.Exec(t, db, `INSERT INTO whitelists(id,tenant_id,category) VALUES(gen_random_uuid(),$1,'vector_db')`, c.Tenant)
	cloud := check("tidb_on_qdrant", generated, false)
	j := c.claim("ingest")
	if _, err := store.AdvanceIngest(ctx, j, c.indexActor(j), c.readSource(j), domain.IngestStep{Next: "indexing"}); !errors.Is(err, domain.ErrIndexChanged) {
		t.Fatal("jumped to indexing", err)
	}
	pgtest.Exec(t, db, `UPDATE documents SET indexing_status='indexing' WHERE id=$1`, doc)
	if _, err := store.AdvanceIngest(ctx, j, c.indexActor(j), c.readSource(j), domain.IngestStep{Next: "indexing"}); err != nil {
		t.Fatal(err)
	}
	j = c.claim("refresh")
	if err := store.PinIndex(ctx, j, initial); !errors.Is(err, domain.ErrIndexChanged) {
		t.Fatal("pinned stale route", err)
	}
	if err := store.PinIndex(ctx, j, cloud); err != nil {
		t.Fatal(err)
	}
	if err := store.PinIndex(ctx, j, cloud); err != nil {
		t.Fatal("repeated commit", err)
	}
	pgtest.Exec(t, db, `DELETE FROM whitelists`)
	check("tidb_on_qdrant", generated, true)
	var shared string
	if err := db.QueryRow(ctx, `SELECT b.collection_name FROM dataset_collection_bindings b JOIN datasets d ON b.id=d.collection_binding_id WHERE d.id=$1`, ds).Scan(&shared); err != nil {
		t.Fatal(err)
	}
	set := func(kind string) {
		pgtest.Exec(t, db, `UPDATE datasets SET index_struct=jsonb_build_object('type',$2::text,'vector_store',jsonb_build_object('class_prefix','old'))::text WHERE id=$1`, ds, kind)
	}
	set("qdrant")
	check("qdrant", shared, true)
	pgtest.Exec(t, db, `UPDATE datasets SET collection_binding_id=NULL WHERE id=$1`, ds)
	check("qdrant", "old", true)
	set("pgvector")
	check("pgvector", "old", true)
	if _, err := store.Index(ctx, uuid.NewString(), ds); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if err := store.Finish(ctx, j, nil); err != nil {
		t.Fatal(err)
	}
	c.call(key, "DELETE", "/"+ds+"/documents/"+doc, nil, 204)
	purge := c.claim("purge")
	if purge.Details["backend"] != "pgvector" || purge.Details["collection"] != "old" {
		t.Fatal("cleanup lost route")
	}
}

// The seekdb entry point in the 1.21.1 package delegates to OceanBaseVectorFactory.
func TestSeekDBVectorRoute(t *testing.T) {
	t.Setenv("VECTOR_STORE", "seekdb")
	t.Setenv("VECTOR_STORE_WHITELIST_ENABLE", "false")
	t.Setenv("VECTOR_INDEX_NAME_PREFIX", "OBVector")
	c := setup(t)
	ds := c.highQuality(c.key(), "seekdb")
	k, err := c.svc.Store.Index(t.Context(), c.Tenant, ds)
	want := "obvector_" + strings.ReplaceAll(ds, "-", "_") + "_node"
	if err != nil || k.Backend != "oceanbase" || k.Collection != want || k.Pinned || c.svc.SpaceBackend != k.Backend || c.svc.Vectors[k.Backend] == nil || c.svc.Vectors["seekdb"] != c.svc.Vectors[k.Backend] {
		t.Fatal(k, err)
	}
}
