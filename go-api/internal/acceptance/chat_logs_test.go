package acceptance_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestChatLogConsole(t *testing.T) {
	m := monitorSetup(t)
	root := "apps/" + m.app + "/chat-conversations"
	get := func(path string, want int) object {
		t.Helper()
		return m.JSON("GET", root+path, nil, want)
	}
	// Agent creation also makes an empty debug conversation. It appears
	// without a keyword but cannot satisfy a message-backed search.
	if initial := get("", 200); initial["total"] != float64(2) || get("?keyword=Debugging", 200)["total"] != float64(0) {
		t.Fatal(initial)
	}
	m.exec(`UPDATE conversations SET is_deleted=true WHERE app_id=$1 AND id<>$2`, m.app, m.conversation)
	user, web, cfg := uuid.NewString(), uuid.NewString(), uuid.NewString()
	m.exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id)VALUES($1,$2,$3,'web_app','Web_10%')`, user, m.Tenant, m.app)
	m.exec(`INSERT INTO app_model_configs(id,app_id,model,opening_statement,pre_prompt)VALUES($1,$2,'{"name":"past"}','Hi','Prompt')`, cfg, m.app)
	m.exec(`UPDATE accounts SET name='Viewer',timezone='Asia/Shanghai' WHERE id=$1`, m.Account)
	m.exec(`UPDATE conversations SET app_model_config_id=$2,updated_at='2026-01-01 10:00:59.999999',introduction='Intro' WHERE id=$1`, m.conversation, cfg)
	m.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,created_at,updated_at,from_end_user_id,summary,override_model_configs)
     VALUES($1,$2,'advanced-chat','Direct','{}','normal','api','2026-01-01 09:00','2026-01-01 09:20',$3,'Override','{"model":{"name":"web"},"private":"private","pre_prompt":"debug"}')`, web, m.app, user)
	m.exec(`INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,from_end_user_id)
        VALUES($1,$2,'{}','hello','[]',0,'goodbye',0,'USD','api',$3)`, m.app, web, user)
	m.exec(`INSERT INTO message_feedbacks(app_id,conversation_id,message_id,from_source,rating) VALUES ($1,$2,$3,'user','like'),($1,$2,$3,'admin','dislike')`, m.app, m.conversation, m.message)
	m.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_account_id,is_deleted) VALUES
        (gen_random_uuid(),$1,'agent','Hidden','{}','normal','console',$2,true)`, m.app, m.Account)
	page := get("?limit=1", 200)
	first := page["data"].([]any)[0].(object)
	if page["total"] != float64(2) || page["has_more"] != true || first["id"] != m.conversation || first["from_account_name"] != "Viewer" || first["read_at"] != nil ||
		first["message_count"] != float64(1) || first["summary"] != "delegate" || first["status_count"] != nil ||
		first["user_feedback_stats"].(object)["like"] != float64(1) || first["admin_feedback_stats"].(object)["dislike"] != float64(1) {
		t.Fatal(page)
	}
	simple := first["model_config"].(object)
	if len(simple) != 2 || simple["pre_prompt"] != "Prompt" || simple["model"].(object)["name"] != "past" {
		t.Fatal(simple)
	}
	for _, query := range []string{"?sort_by=created_at", "?sort_by=-updated_at", "?account_ids=" + m.Account, "?keyword=iNTrO", "?keyword=DELEGATE", "?start=2026-01-01+18:00&end=2026-01-01+18:00"} {
		if got := get(query, 200)["data"].([]any); len(got) == 0 || got[0].(object)["id"] != m.conversation {
			t.Fatal(query, got)
		}
	}
	for _, query := range []string{"?page=2&limit=1", "?sort_by=-created_at", "?sort_by=updated_at", "?end_user_ids=" + user, "?keyword=wEB_10%25", "?keyword=%25", "?keyword=_", "?keyword=GOODBYE"} {
		got := get(query, 200)["data"].([]any)
		if len(got) == 0 || got[0].(object)["id"] != web || got[0].(object)["summary"] != "Override" || got[0].(object)["from_end_user_session_id"] != "Web_10%" {
			t.Fatal(query, got)
		}
		if strings.HasPrefix(query, "?keyword=") && len(got) != 1 {
			t.Fatal(query, got)
		}
	}
	if page := get("?page=3&limit=1", 200); page["total"] != float64(2) || page["has_more"] != false || len(page["data"].([]any)) != 0 {
		t.Fatal(page)
	}
	if get("?end_user_ids="+user+"&account_ids="+uuid.NewString()+"&account_ids="+m.Account, 200)["total"] != float64(2) {
		t.Fatal("identity union")
	}
	for _, q := range []string{"?annotation_status=annotated", "?end_user_ids=" + uuid.NewString(), "?start=2026-01-01+18:01"} {
		if get(q, 200)["total"] != float64(0) {
			t.Fatal(q)
		}
	}
	for _, q := range []string{"?page=100000", "?limit=0", "?sort_by=-name", "?end_user_ids=bad", "?account_ids=", "?x" + strings.Repeat("&account_ids="+m.Account, 101), "?annotation_status=invalid"} {
		get(q, 422)
	}
	get("?start=2026-01-01+19:00&end=2026-01-01+18:00", 400)
	get("/"+uuid.NewString(), 404)
	detail := get("/"+m.conversation, 200)
	config := detail["model_config"].(object)
	if len(config) != 6 || config["opening_statement"] != "Hi" || len(config["user_input_form"].([]any)) != 0 || config["agent_mode"].(object)["enabled"] != false || detail["introduction"] != "Intro" {
		t.Fatal(detail)
	}
	if override := get("/"+web, 200)["model_config"].(object); override["private"] != nil || override["model"].(object)["name"] != "web" || override["agent_mode"] != nil {
		t.Fatal(override)
	}
	stamp := func() string {
		t.Helper()
		var value string
		err := m.Storage.PG.QueryRow(t.Context(), `SELECT read_account_id::text||'/'||read_at::text FROM conversations WHERE id=$1 AND updated_at='2026-01-01 10:00:59.999999'`, m.conversation).Scan(&value)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	saved := stamp()
	get("/"+m.conversation, 200)
	if !strings.HasPrefix(saved, m.Account+"/") || stamp() != saved {
		t.Fatal("first reader changed")
	}
	// Workflow counts follow messages. Missing runs and foreign app runs
	// count as messages but cannot contribute to the user's workflow totals.
	for _, status := range []string{"succeeded", "failed", "paused", "partial-succeeded", "stopped", "foreign", "missing"} {
		run, app := uuid.NewString(), m.app
		if status == "foreign" {
			app, status = m.flow, "succeeded"
		}
		if status != "missing" {
			m.exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
            VALUES($1,$2,$3,$4,'chat','app-run','release:1',$5,'account',$6)`, run, m.Tenant, app, m.workflow, status, m.Account)
		}
		m.exec(`INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,workflow_run_id,from_account_id)
            VALUES($1,$2,'{}','run','[]',0,'ok',0,'USD','console',$3,$4)`, m.app, m.conversation, run, m.Account)
	}
	got := get("?account_ids="+m.Account, 200)["data"].([]any)[0].(object)
	if got["read_at"] == nil || got["message_count"] != float64(8) {
		t.Fatal(got)
	}
	count := got["status_count"].(object)
	for _, key := range []string{"success", "failed", "partial_success", "paused"} {
		if count[key] != float64(1) {
			t.Fatal(count)
		}
	}
	m.JSON("GET", "apps/"+m.flow+"/chat-conversations", nil, 404)
	m.exec(`UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2`, m.Tenant, m.Account)
	get("", 403)
	get("/"+m.conversation, 403)
}
