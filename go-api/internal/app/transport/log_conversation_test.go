package transport_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLogExportConversation(t *testing.T) {
	f := setup(t)
	app, _, path := exportFixture(t, f, "conversation")
	sc := domain.Scope{Tenant: f.tenant, Account: f.account, App: app}
	conv, user := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `UPDATE accounts SET timezone='UTC' WHERE id=$1`, f.account)
	pgtest.Exec(t, f.db, `UPDATE apps SET mode='advanced-chat' WHERE id=$1`, app)
	pgtest.Exec(t, f.db, `INSERT INTO end_users(id,tenant_id,app_id,type,session_id)VALUES($1,$2,$3,'api','visitor')`, user, sc.Tenant, app)
	// The first full page is a keyword miss. Empty conversations still count in a preview.
	pgtest.Exec(t, f.db, `INSERT INTO conversations(app_id,mode,name,inputs,status,from_source,invoke_from,from_account_id,created_at,updated_at)
 SELECT $1,'advanced-chat','empty','{}','normal','console','explore',$2,'2023-01-01','2024-01-01' FROM generate_series(1,500)`, app, sc.Account)
	pgtest.Exec(t, f.db, `INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,invoke_from,from_end_user_id,created_at,updated_at)
 VALUES($1,$2,'advanced-chat','matched','{}','normal','api','service-api',$3,'2023-02-01','2024-02-01 11:10:59.999999'),
 (gen_random_uuid(),$2,'advanced-chat','hidden','{}','normal','api','debugger',$3,'2023-02-01','2024-02-01')`, conv, app, user)
	pgtest.Exec(t, f.db, `INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at)
 SELECT md5(n::text)::uuid,$1,$2,gen_random_uuid(),'chat','app-run','v1',CASE WHEN n=1 THEN 'failed' WHEN n=2 THEN 'paused' ELSE 'partial-succeeded' END,'end_user',$3,'2024-01-01' FROM generate_series(1,3) n`, sc.Tenant, app, user)
	pgtest.Exec(t, f.db, `INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,workflow_run_id)
 SELECT md5(n::text)::uuid,$1,$2,'{}',CASE WHEN n=1 THEN 'abc%z' ELSE 'unrelated' END,'[]',0,'reply',0,'USD','api','2024-01-01',CASE WHEN n<=3 THEN md5(n::text)::uuid END FROM generate_series(1,503) n`, app, conv)
	pgtest.Exec(t, f.db, `INSERT INTO message_feedbacks(app_id,conversation_id,message_id,from_source,rating,content,updated_at)
 VALUES($1,$2,md5('1')::uuid,'user','dislike','old','2024-01-01'),($1,$2,md5('1')::uuid,'user','like','latest','2024-01-02'),($1,$2,md5('1')::uuid,'admin','dislike','ignored','2024-01-03')`, app, conv)
	check := func(q string, logs, rows int) {
		t.Helper()
		counts := f.call("GET", path+"/preview"+q, "", 200)["counts"].(map[string]any)
		if counts["conversation_count"] != float64(logs) || counts["message_count"] != float64(rows) {
			t.Fatal(q, counts)
		}
	}
	check("", 501, 503)
	check("?end_user_ids="+user, 1, 503)
	check("?account_ids="+sc.Account, 500, 0)
	check("?keyword=abc%25", 1, 503)
	check("?keyword=abc_", 0, 0)
	check("?keyword=VISITOR", 1, 503)
	check("?annotation_status=annotated", 0, 0)
	check("?start=2024-02-01+11:10&end=2024-02-01+11:10", 1, 503)
	check("?start=2024-02-01+11:10&sort_by=created_at", 0, 0)
	check("?start=2024-02-01+11:11", 0, 0)
	keyword := "abc%"
	seen := map[string]bool{}
	var feedback int
	counts, err := f.store.ConversationExport(t.Context(), sc, "advanced-chat", domain.ExportFilters{Keyword: &keyword}, func(r domain.LogRow) error {
		if seen[r.Message] || r.User != "visitor" || r.Status != "paused" || r.Conversation != conv || r.Response != "reply" {
			t.Fatal(r)
		}
		seen[r.Message] = true
		if r.Rating != "" {
			if r.Rating != "like" || r.Feedback != "latest" || r.Input != "abc%z" {
				t.Fatal(r)
			}
			feedback++
		}
		return nil
	})
	if err != nil || counts.Logs != 1 || counts.Rows != 503 || len(seen) != 503 || feedback != 1 {
		t.Fatal(counts, err, len(seen), feedback)
	}
	pgtest.Exec(t, f.db, `UPDATE conversations SET is_deleted=true WHERE id=$1`, conv)
	check("", 500, 0)
}
