package knowledge_test

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"strings"
	"testing"
)

func TestDocumentSummaryStatus(t *testing.T) {
	c := setup(t)
	key := c.key()
	ds := c.economy(key, "总结")
	doc := c.createText(key, ds, "test", "hello", nil)
	c.indexed(doc)
	path := "datasets/" + ds + "/documents/"
	detail := path + doc + "/summary-status"
	if got := c.JSON("GET", detail, nil, 200); got["total_segments"] != 0.0 {
		t.Fatal(got)
	}
	c.JSON("GET", path+uuid.NewString()+"/summary-status", nil, 404)
	created := c.call(key, "POST", "/"+ds+"/documents/"+doc+"/segments", object{"segments": []object{{"content": "a"}, {"content": "b"}, {"content": "c"}}}, 200)["data"].([]any)
	seg := created[0].(object)["id"]
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO document_segment_summaries(id,dataset_id,document_id,chunk_id,summary_content,status,enabled)
 VALUES(gen_random_uuid(),$1,$2,$3,$4,'completed',true),(gen_random_uuid(),$1,$2,$3,'hidden','error',false),
 (gen_random_uuid(),$1,$2,$5,NULL,'timeout',true)`, ds, doc, seg, strings.Repeat("字", 110), created[1].(object)["id"])
	got := c.JSON("GET", detail, nil, 200)
	counts := got["summary_status"].(object)
	entries := got["summaries"].([]any)
	if counts["not_started"] != 1.0 || counts["timeout"] != 1.0 || counts["completed"] != 1.0 || entries[0].(object)["summary_preview"] != strings.Repeat("字", 100)+"..." || entries[2].(object)["created_at"] != nil {
		t.Fatal(got)
	}
	generate := func(want int, ids ...string) {
		t.Helper()
		c.JSON("POST", path+"generate-summary", object{"document_list": ids}, want)
	}
	generate(400, doc)
	pgtest.Exec(t, c.Storage.PG, `UPDATE datasets SET indexing_technique='high_quality' WHERE id=$1`, ds)
	generate(400, doc)
	pgtest.Exec(t, c.Storage.PG, `UPDATE datasets SET summary_index_setting='{"enable":true}' WHERE id=$1`, ds)
	generate(404, doc, uuid.NewString())
	generate(200, doc)
	var jobs int
	if err := c.Storage.PG.QueryRow(t.Context(), `SELECT count(*) FROM go_knowledge_jobs j JOIN documents d ON j.document_id=d.id WHERE j.kind='summary' AND d.need_summary AND d.id=$1`, doc).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatal(jobs, err)
	}
}
func TestRecentAutoDisableLogs(t *testing.T) {
	c := setup(t)
	ds := c.economy(c.key(), "logs")
	id := uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO dataset_auto_disable_logs(id,tenant_id,dataset_id,document_id,notified,created_at) VALUES
 (gen_random_uuid(),$1,$2,$3,false,now()),(gen_random_uuid(),$1,$2,gen_random_uuid(),false,now()-interval '31 days'),
 (gen_random_uuid(),gen_random_uuid(),$2,gen_random_uuid(),false,now())`, c.Tenant, ds, id)
	path := "datasets/" + ds + "/auto-disable-logs"
	if got := c.JSON("GET", path, nil, 200); got["count"] != 0.0 {
		t.Fatal(got)
	}
	c.svc.Auth.Config.BillingEnabled = true
	c.svc.Auth.SaaS = uploadPlan{}
	if got := c.JSON("GET", path, nil, 200); got["count"] != 1.0 || got["document_ids"].([]any)[0] != id {
		t.Fatal(got)
	}
}
