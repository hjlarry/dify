package adapter

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAnalyticSQLBootstrap(t *testing.T) {
	ctx := t.Context()
	admin := pgtest.Empty(t)
	cfg := admin.Config().ConnConfig
	v := &AnalyticSQL{VectorDatabase: VectorDatabase{Host: cfg.Host, Port: int(cfg.Port), User: cfg.User, Password: "local", Database: "knowledgebase", Min: 1, Max: 2}, Namespace: "Lab"}
	defer v.Close()
	k := domain.Index{Backend: "analyticdb", Dataset: "own", Tenant: "local", Collection: "OldCollection"}
	db, tbl, err := v.open(ctx, k)
	if err != nil || tbl != `"lab"."oldcollection"` {
		t.Fatal(tbl, err)
	}
	for range 2 {
		if err := v.ensureDatabase(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	ddl := strings.Join(v.ddl(k, tbl, 128), ";")
	for _, part := range []string{`"oldcollection_embedding_idx"`, "DISTRIBUTED BY (id)", "SET STORAGE PLAIN", "USING ann(vector) WITH(dim='128',distancemeasure='cosine',pq_enable=0)", "USING gin(to_tsvector)"} {
		if !strings.Contains(ddl, part) {
			t.Fatal(ddl)
		}
	}
	pgtest.Exec(t, db, "CREATE SCHEMA lab;CREATE TEXT SEARCH CONFIGURATION zh_cn (COPY=simple);"+analyticTSQuery+";"+`CREATE TABLE lab.oldcollection(id text PRIMARY KEY,vector real[],ref_doc_id text,page_content text,metadata_ jsonb,to_tsvector tsvector);
 INSERT INTO lab.oldcollection(id,ref_doc_id,metadata_) VALUES
 ('a','same','{"dataset_id":"own","doc_id":"same"}'),
 ('b','same','{"dataset_id":"own","doc_id":"same"}'),
 ('c','same','{"dataset_id":"foreign","doc_id":"same"}'),
 ('d','stale','{"dataset_id":"own","doc_id":"stale"}')`)
	count := func(n int) {
		t.Helper()
		var got int
		if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM "+tbl).Scan(&got); err != nil || got != n {
			t.Fatal(got, err)
		}
	}
	if err := v.VerifyAndPrune(ctx, k, []string{"same", "missing"}); err != domain.ErrVectorStore {
		t.Fatal(err)
	}
	count(4)
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: "same", Document: "doc", Dataset: "own"}, Content: "Dify workflow", Vector: []float64{1, 0}}
	for range 2 {
		if err := v.Upsert(ctx, k, []domain.Point{p}); err != nil {
			t.Fatal(err)
		}
		count(3)
	}
	if err := v.VerifyAndPrune(ctx, k, []string{"same"}); err != nil {
		t.Fatal(err)
	}
	count(2)
	if rows, err := v.Search(ctx, k, domain.VectorQuery{Text: "workflow", Limit: 1}); err != nil || len(rows) != 1 || rows[0].Node != "same" || rows[0].Score <= 0 {
		t.Fatal(rows, err)
	}
	if err := v.Delete(ctx, k, []string{"same"}); err != nil {
		t.Fatal(err)
	}
	count(1)
}
