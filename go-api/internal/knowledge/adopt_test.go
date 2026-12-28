package knowledge_test

import (
	"os"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestResumeLegacyJobs(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	t.Setenv("KEYWORD_DATA_SOURCE_TYPE", "database")
	c := setup(t)
	key, ctx := c.key(), t.Context()
	pg := c.Storage.PG
	w := usecase.Worker{Service: c.svc}
	high := c.highQuality(key, "summarizing")
	c.vectors()
	llm := &summaries{}
	c.svc.Models, c.svc.Generator = estimateModel{}, llm
	summary := c.createText(key, high, "test", "one!!two", object{"process_rule": customRule()})
	c.ingest()
	c.refresh()
	pgtest.Exec(t, pg, `UPDATE datasets SET summary_index_setting='{"enable":true,"model_name":"summary","model_provider_name":"test"}' WHERE id=$1`, high)
	pgtest.Exec(t, pg, `UPDATE documents SET need_summary=true WHERE id=$1`, summary)
	pgtest.Exec(t, pg, `INSERT INTO document_segment_summaries(id,dataset_id,document_id,chunk_id,status)
 SELECT gen_random_uuid(),dataset_id,document_id,id,CASE WHEN position=1 THEN 'generating' ELSE 'completed' END FROM document_segments WHERE document_id=$1`, summary)
	ds := c.economy(key, "adopt")
	staged := c.createText(key, ds, "staged", "original", nil)
	c.ingest()
	pgtest.Exec(t, pg, `UPDATE document_segments SET content='handmade' WHERE document_id=$1`, staged)
	for _, status := range []string{"waiting", "parsing", "cleaning", "splitting", "indexing", "error", "paused"} {
		doc := c.createText(key, ds, status, status, nil)
		pgtest.Exec(t, pg, "UPDATE documents SET indexing_status=$2 WHERE id=$1", doc, status)
	}
	pgtest.Exec(t, pg, "DELETE FROM go_knowledge_jobs WHERE dataset_id=$1", ds)
	c.createText(key, ds, "queued", "queued", nil)
	migration, e := os.ReadFile("../../migrations/002_resume_knowledge.sql")
	if e != nil {
		t.Fatal(e)
	}
	for range 2 {
		pgtest.Exec(t, pg, string(migration))
	}
	var jobs int
	if e = pg.QueryRow(ctx, "SELECT count(*) FROM go_knowledge_jobs").Scan(&jobs); e != nil || jobs != 8 {
		t.Fatal(jobs, e)
	}
	drain := func() {
		t.Helper()
		for range 30 {
			ok, e := w.RunOnce(ctx)
			if e != nil {
				t.Fatal(e)
			}
			if !ok {
				return
			}
		}
		t.Fatal("queue did not converge")
	}
	drain()
	if llm.calls != 1 {
		t.Fatal("regenerated completed summary", llm.calls)
	}
	c.expectText(key, ds, "handmade", "handmade")
	c.expectText(key, ds, "original", "")
	for _, word := range []string{"waiting", "parsing", "cleaning", "splitting", "indexing", "queued"} {
		c.expectText(key, ds, word, word)
	}
	c.expectText(key, ds, "error", "")
	c.expectText(key, ds, "paused", "")
	var paused string
	if e := pg.QueryRow(ctx, "SELECT id::text FROM documents WHERE dataset_id=$1 AND indexing_status='paused'", ds).Scan(&paused); e != nil {
		t.Fatal(e)
	}
	c.JSON("PATCH", "datasets/"+ds+"/documents/"+paused+"/processing/resume", nil, 204)
	drain()
	c.expectText(key, ds, "paused", "paused")
	pgtest.Exec(t, pg, string(migration))
	if ok, e := w.RunOnce(ctx); ok || e != nil {
		t.Fatal("unexpected adoption after completion", ok, e)
	}
}
