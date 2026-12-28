package knowledge_test

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type summaries struct {
	calls  int
	during func()
	vision bool
	last   provider.LLMRequest
}

func (m *summaries) InvokeLLM(ctx context.Context, r provider.LLMRequest, emit func(provider.Chunk) error) error {
	m.calls++
	m.last = r
	if m.during != nil {
		m.during()
	}
	return estimateModel{}.InvokeLLM(ctx, r, emit)
}

func TestSummaryPublication(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.highQuality(key, "summaries")
	v := c.vectors()
	model := &summaries{}
	c.svc.Models, c.svc.Generator = estimateModel{}, model
	pgtest.Exec(t, c.Storage.PG, `UPDATE datasets SET summary_index_setting='{"enable":true,"model_name":"summary","model_provider_name":"test"}' WHERE id=$1`, ds)
	doc := c.createText(key, ds, "test", "material!!other", object{"process_rule": customRule()})
	c.ingest()
	c.refresh()
	status := func(done, pending, waiting float64) {
		t.Helper()
		result := c.JSON("GET", "datasets/"+ds+"/documents/"+doc+"/summary-status", nil, 200)
		counts := result["summary_status"].(object)
		if counts["completed"] != done || counts["generating"] != pending || counts["not_started"] != waiting {
			t.Fatal(result)
		}
	}
	run := func() domain.Job {
		t.Helper()
		j := c.claim("summary")
		if e := c.svc.Summarize(ctx, j); e != nil {
			t.Fatal(e)
		}
		return j
	}
	run()
	status(0, 0, 2)
	model.during = func() { status(0, 1, 1) }
	first := run()
	model.during = nil
	status(0, 1, 1)
	if e := c.svc.Summarize(ctx, first); !errors.Is(e, domain.ErrLease) {
		t.Fatal(e)
	}
	j := c.claim("refresh")
	v.fail = true
	if e := c.svc.Refresh(ctx, j); !errors.Is(e, domain.ErrVectorStore) {
		t.Fatal(e)
	}
	status(0, 1, 1)
	v.fail = false
	c.expire(j)
	c.refresh()
	status(1, 0, 1)
	run()
	c.refresh()
	status(2, 0, 0)
	if model.calls != 2 || len(v.rows) != 4 {
		t.Fatal(model.calls, v.rows)
	}
	var n int
	if e := c.Storage.PG.QueryRow(ctx, `SELECT count(*) FROM document_segment_summaries WHERE document_id=$1 AND tokens=6 AND status='completed'`, doc).Scan(&n); e != nil || n != 2 {
		t.Fatal(n, e)
	}
	v.search = func(k domain.Index, q domain.VectorQuery) []domain.Point {
		var out []domain.Point
		for _, p := range v.rows {
			if p.Summary {
				p.Score = .74
				out = append(out, p)
			}
		}
		return out
	}
	rows := c.recalled(key, ds, "digest")
	if len(rows) != 2 || rows[0].(object)["summary"] != "digest" || rows[1].(object)["summary"] != "digest" {
		t.Fatal(rows)
	}
	generate := func() {
		c.JSON("POST", "datasets/"+ds+"/documents/generate-summary", object{"document_list": []string{doc}}, 200)
		run()
	}
	generate()
	run()
	c.refresh()
	run()
	c.refresh()
	if model.calls != 4 || len(v.rows) != 4 {
		t.Fatal("regeneration", model.calls, v.rows)
	}
	status(2, 0, 0)
	generate()
	stale := c.claim("summary")
	seg := stale.IDs("segments")[0]
	model.during = func() {
		c.call(key, "POST", "/"+ds+"/documents/"+doc+"/segments/"+seg, object{"segment": object{"content": "manual", "summary": "author"}}, 200)
	}
	if err := c.svc.Summarize(ctx, stale); !errors.Is(err, domain.ErrIndexChanged) {
		t.Fatal("stale accepted", err)
	}
	model.during = nil
	c.expire(stale)
	run()
	if model.calls != 5 {
		t.Fatal("regenerated superseded segment")
	}
	run()
	c.refresh()
	c.refresh()
	status(2, 0, 0)
	rows = c.recalled(key, ds, "digest")
	var manual bool
	for _, rec := range rows {
		row := rec.(object)
		if row["segment"].(object)["id"] == seg && row["summary"] == "author" && row["segment"].(object)["content"] == "manual" {
			manual = true
		}
	}
	if !manual || len(v.rows) != 4 {
		t.Fatal("manual edit lost", rows, v.rows)
	}
}
func (m *summaries) Schema(context.Context, provider.Model) (domain.Object, error) {
	if m.vision {
		return domain.Object{"features": []any{"vision"}}, nil
	}
	return domain.Object{}, nil
}

func TestSummaryImageScope(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.highQuality(key, "illustrated")
	c.vectors()
	model := &summaries{vision: true}
	c.svc.Models, c.svc.Generator = estimateModel{}, model
	save := func(name string) string {
		u, e := c.svc.Files.Save(ctx, domain.Scope{Tenant: c.Tenant, Account: c.Account}, domain.FileInput{Name: name, Media: "image/png", Data: []byte("image")}, false)
		if e != nil {
			t.Fatal(e)
		}
		return u.ID
	}
	inline, other, bound := save("one.png"), save("other.png"), save("bound.png")
	pgtest.Exec(t, c.Storage.PG, `UPDATE upload_files SET created_by=gen_random_uuid() WHERE id=$1`, other)
	doc := c.createText(key, ds, "pictures", "![one](/files/"+inline+"/image-preview) ![other](/files/"+other+"/image-preview)", nil)
	c.ingest()
	c.refresh()
	pgtest.Exec(t, c.Storage.PG, `UPDATE datasets SET summary_index_setting='{"enable":true,"model_name":"summary","model_provider_name":"test"}' WHERE id=$1`, ds)
	generate := func() {
		t.Helper()
		c.JSON("POST", "datasets/"+ds+"/documents/generate-summary", object{"document_list": []string{doc}}, 200)
		for range 2 {
			if e := c.svc.Summarize(ctx, c.claim("summary")); e != nil {
				t.Fatal(e)
			}
		}
		c.refresh()
	}
	check := func(name string) {
		t.Helper()
		content, _ := model.last.Messages[0]["content"].([]any)
		if len(content) != 2 {
			t.Fatalf("image count for %s: %d", name, len(content))
		}
		image := content[0].(object)
		if image["filename"] != name || image["base64_data"] != "aW1hZ2U=" || image["detail"] != "low" || content[1].(object)["type"] != "text" {
			t.Fatal(content)
		}
	}
	generate()
	check("one.png")
	rows := c.recalled(key, ds, "illustration")
	seg := rows[0].(object)["segment"].(object)["id"].(string)
	c.call(key, "POST", "/"+ds+"/documents/"+doc+"/segments/"+seg, object{"segment": object{"attachment_ids": []string{bound}}}, 200)
	c.refresh()
	generate()
	check("bound.png")
	model.vision = false
	generate()
	if _, ok := model.last.Messages[0]["content"].(string); !ok {
		t.Fatal("sent image to text-only model")
	}
}
