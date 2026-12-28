package knowledge_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestCSVRecordDiagnostics(t *testing.T) {
	in := "\ufeffQuestion,Answer\r\n\"Who,\nwhere?\",Here\r\nno answer\r\nbad,\xff\nnull,\x00\nx,y,z\nOK,yes"
	valid, report := domain.ParseSegmentCSV([]byte(in), "qa_model")
	if len(valid) != 2 || *valid[0].Content != "Who,\nwhere?" || report.Success != 2 || report.Failed != 4 {
		t.Fatal(valid, report)
	}
	for i, err := range report.Errors {
		if err.Row != 4+i {
			t.Fatal(err)
		}
	}
	for _, data := range []string{"", " \r\n ", "q,a\n", "q\nquestion\n"} {
		if valid, report = domain.ParseSegmentCSV([]byte(data), "qa_model"); len(valid) != 0 || len(report.Errors) != 1 {
			t.Fatal(valid, report)
		}
	}
	_, report = domain.ParseSegmentCSV([]byte("q,a\n"+strings.Repeat("bad\n", 125)), "qa_model")
	if report.Failed != 125 || len(report.Errors) != 101 {
		t.Fatal(report)
	}
}

func (c *fixture) claim(kind string) domain.Job {
	c.T.Helper()
	job, ok, err := c.svc.Store.Claim(c.T.Context(), []string{kind}, time.Minute)
	if err != nil || !ok || job.Kind != kind {
		c.T.Fatal(kind, ok, err)
	}
	return job
}
func TestDurableCSVImport(t *testing.T) {
	ctx := t.Context()
	c := setup(t)
	svc, db, key := c.svc, c.Storage.PG, c.key()
	ds := c.economy(key, "csv")
	id := c.createText(key, ds, "doc", "test", nil)
	c.indexed(id)
	if err := svc.Store.Finish(ctx, c.claim("ingest"), nil); err != nil {
		t.Fatal(err)
	}
	path := "datasets/" + ds + "/documents/" + id + "/segments"
	start := func(file string, want int) string {
		r := c.JSON("POST", path+"/batch_import", object{"upload_file_id": file}, want)
		if want != 200 {
			return ""
		}
		if r["job_status"] != "waiting" {
			t.Fatal(r)
		}
		return r["job_id"].(string)
	}
	start(upload(t, c, "bad.txt", "test"), 400)
	public := start(upload(t, c, "test.csv", "content\nfirst\nbad,extra\n\"a\nb\"\n"), 200)
	status := "datasets/batch_import_status/" + public
	if _, _, err := svc.Store.ImportReport(ctx, uuid.NewString(), public); !errors.Is(err, domain.ErrImport) {
		t.Fatal(err)
	}
	first := c.claim("csv")
	if err := svc.Store.Renew(ctx, first, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := svc.Store.Claim(ctx, []string{"csv"}, time.Minute); ok || err != nil {
		t.Fatal("double claim", err)
	}
	pgtest.Exec(t, db, "UPDATE go_knowledge_jobs SET available_at=now()-interval '1 second' WHERE id=$1", first.ID)
	second := c.claim("csv")
	if second.Lease == first.Lease || second.Attempt != 2 {
		t.Fatal(second)
	}
	if err := svc.ImportCSV(ctx, first); !errors.Is(err, domain.ErrLease) {
		t.Fatal("expired worker committed", err)
	}
	if err := svc.ImportCSV(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportCSV(ctx, second); !errors.Is(err, domain.ErrLease) {
		t.Fatal("duplicate completion", err)
	}
	if c.JSON("GET", status, nil, 200)["job_status"] != "waiting" {
		t.Fatal("premature success")
	}
	next := c.claim("refresh")
	if err := svc.Store.Retry(ctx, next, 0, "temporary"); err != nil {
		t.Fatal(err)
	}
	next = c.claim("refresh")
	var report domain.ImportReport
	raw, _ := json.Marshal(next.Details["report"])
	if json.Unmarshal(raw, &report) != nil || report.Success != 2 || report.Failed != 1 || report.Errors[0].Row != 3 {
		t.Fatal(report)
	}
	if err := svc.Store.Finish(ctx, next, &report); err != nil {
		t.Fatal(err)
	}
	if got := c.JSON("GET", status, nil, 200); got["job_status"] != "completed" || got["result"].(object)["success_count"] != 2.0 {
		t.Fatal(got)
	}
	if got := c.JSON("GET", path, nil, 200); got["total"] != 2.0 {
		t.Fatal(got)
	}
	pgtest.Exec(t, db, "UPDATE go_knowledge_jobs SET completed_at=now()-interval '11 minutes' WHERE id=$1", next.ID)
	if err := svc.Store.ExpireReports(ctx); err != nil {
		t.Fatal(err)
	}
	c.JSON("GET", status, nil, 404)
	public = start(upload(t, c, "no.csv", "content\nnew"), 200)
	job := c.claim("csv")
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1 AND tenant_id=$2", c.Account, c.Tenant)
	if err := svc.ImportCSV(ctx, job); err != nil {
		t.Fatal(err)
	}
	_, failed, err := svc.Store.ImportReport(ctx, c.Tenant, public)
	if err != nil || failed == nil || failed.Success != 0 || len(failed.Errors) == 0 {
		t.Fatal(failed, err)
	}
	if got := c.JSON("GET", path, nil, 200); got["total"] != 2.0 {
		t.Fatal("revoked actor inserted rows")
	}
}
