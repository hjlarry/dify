package knowledge_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (c *fixture) readSource(j domain.Job) domain.IndexSource {
	c.T.Helper()
	d, err := c.svc.Store.ReadIndexSource(c.T.Context(), j.Scope(), j.Document, "")
	if err != nil {
		c.T.Fatal(err)
	}
	return d
}
func (c *fixture) indexActor(j domain.Job) domain.Scope {
	c.T.Helper()
	a, err := c.svc.Store.IndexActor(c.T.Context(), j, false)
	if err != nil {
		c.T.Fatal(err)
	}
	return a
}

func TestIngestionCheckpointTransaction(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	key := c.key()
	ds := c.economy(key, "transaction")
	doc := c.createText(key, ds, "doc", "hello", nil)
	j := c.claim("ingest")
	a := c.indexActor(j)
	d := c.readSource(j)
	advance := func(phase string) {
		t.Helper()
		next, err := c.svc.Store.AdvanceIngest(ctx, j, a, d, domain.IngestStep{Next: phase})
		if err != nil || next.Status != phase {
			t.Fatal(phase, err, next.Status)
		}
		d = next
	}
	advance("parsing")
	advance("splitting")
	one, two := "你好 文档", "second"
	step := domain.IngestStep{Next: "indexing", Chunks: []domain.IndexChunk{
		{SegmentInput: domain.SegmentInput{Content: &one, Tokens: 3}, Children: []string{"你好", "文档"}},
		{SegmentInput: domain.SegmentInput{Content: &two, Tokens: 1, Attachments: []string{uuid.NewString()}}},
	}}
	foreign := j
	foreign.Lease = uuid.NewString()
	if _, err := c.svc.Store.AdvanceIngest(ctx, foreign, a, d, step); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	bad := d
	bad.Batch = "stale"
	if _, err := c.svc.Store.AdvanceIngest(ctx, j, a, bad, step); !errors.Is(err, domain.ErrIndexChanged) {
		t.Fatal(err)
	}
	if _, err := c.svc.Store.AdvanceIngest(ctx, j, a, d, step); !errors.Is(err, domain.ErrFile) {
		t.Fatal(err)
	}
	var n int
	if err := c.Storage.PG.QueryRow(ctx, "SELECT count(*) FROM document_segments WHERE document_id=$1", doc).Scan(&n); err != nil || n != 0 || c.readSource(j).Status != "splitting" {
		t.Fatal("partial insert", n, err)
	}
	step.Chunks[1].Attachments = nil
	if next, err := c.svc.Store.AdvanceIngest(ctx, j, a, d, step); err != nil || next.Document != "" {
		t.Fatal("stage", err)
	}
	if err := c.svc.Store.Finish(ctx, j, nil); !errors.Is(err, domain.ErrLease) {
		t.Fatal("old delivery acknowledged new phase", err)
	}
	refresh := c.claim("refresh")
	if refresh.ID != j.ID || refresh.Attempt != 1 || refresh.Details["initial"] != true || refresh.Details["batch"] != d.Batch || c.indexActor(refresh).Credential != a.Credential {
		t.Fatal("handoff")
	}
	var ok bool
	if err := c.Storage.PG.QueryRow(ctx, `SELECT d.indexing_status='indexing' AND d.word_count=11 AND d.completed_at IS NULL
 AND d.processing_started_at<=d.parsing_completed_at AND d.parsing_completed_at<=d.splitting_completed_at
 AND (SELECT count(*) FROM document_segments WHERE document_id=d.id AND status='indexing' AND completed_at IS NULL)=2
 AND (SELECT count(*) FROM child_chunks WHERE document_id=d.id AND type='automatic')=2
 FROM documents d WHERE d.id=$1`, doc).Scan(&ok); err != nil || !ok {
		t.Fatal("inconsistent staged rows", err)
	}
}

func TestStopSupersededIngestion(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	key := c.key()
	ds := c.economy(key, "stopped")
	doc := c.createText(key, ds, "doc", "hello", nil)
	j := c.claim("ingest")
	a, d := c.indexActor(j), c.readSource(j)
	path := "datasets/" + ds + "/documents/" + doc + "/processing/"
	c.JSON("PATCH", path+"pause", nil, 204)
	check := func() {
		t.Helper()
		if next, err := c.svc.Store.AdvanceIngest(ctx, j, a, d, domain.IngestStep{Next: "parsing"}); err != nil || next.Document != "" {
			t.Fatal("stale attempt running", err)
		}
	}
	check()
	if !c.readSource(j).Paused {
		t.Fatal("pause lost")
	}
	c.JSON("PATCH", path+"resume", nil, 204)
	j = c.claim("ingest")
	a, d = c.indexActor(j), c.readSource(j)
	c.JSON("PATCH", path+"pause", nil, 204)
	c.JSON("PATCH", path+"resume", nil, 204)
	check()
	j = c.claim("ingest")
	a, d = c.indexActor(j), c.readSource(j)
	pgtest.Exec(t, c.Storage.PG, `DELETE FROM documents WHERE id=$1`, doc)
	check()
	if err := c.svc.Store.Finish(ctx, j, nil); !errors.Is(err, domain.ErrLease) {
		t.Fatal("deleted document blocked queue", err)
	}
}
