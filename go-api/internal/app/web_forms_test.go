package app_test

import (
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

func TestShareFormLinksAndResume(t *testing.T) {
	h := shareHost(t, workflowtest.ApprovalGraph)
	db := h.Storage.PG
	frames := h.stream("POST", "workflows/run", obj{"inputs": obj{"text": "Info"}})
	last := frames[len(frames)-1]
	if last["event"] != "workflow_paused" {
		t.Fatal(last)
	}
	ask := frames[len(frames)-2]["data"].(obj)
	id := ask["form_id"].(string)
	endpoint := "workflow/" + last["workflow_run_id"].(string) + "/events?include_state_snapshot=true"
	snapshot := h.stream("GET", endpoint, nil)
	if snapshot[len(snapshot)-1]["event"] != "workflow_paused" {
		t.Fatal(snapshot)
	}
	web := "form/human_input/" + ask["form_token"].(string)
	var mail string
	if err := db.QueryRow(t.Context(), `SELECT access_token FROM human_input_form_recipients WHERE form_id=$1 AND recipient_type IN ('email_member','email_external')`, id).Scan(&mail); err != nil {
		t.Fatal(err)
	}
	email := "form/human_input/" + mail
	token := h.token
	h.token = ""
	h.web("GET", "form/human_input/unknown", nil, 404)
	page := h.web("GET", web, nil, 200)
	if page["form_content"] != "Info {{#$output.note#}}" || page["resolved_default_values"].(obj)["note"] != "Info" || page["site"].(obj)["end_user_id"] != nil || page["site"].(obj)["app_id"] != h.app {
		t.Fatal(page)
	}
	h.web("POST", web, obj{"inputs": obj{"note": "hi"}, "action": "bad"}, 400)
	pgtest.Exec(t, db, "UPDATE apps SET enable_site=false WHERE id=$1", h.app)
	if p := h.web("GET", email, nil, 200); p["site"].(obj)["enable_site"] != false {
		t.Fatal(p)
	}
	body := obj{"inputs": obj{"note": "已处理"}, "action": "ok", "user": "spoof"}
	h.web("POST", email, body, 200)
	h.web("POST", web, body, 412)
	h.web("GET", email, nil, 412)
	var attributed bool
	if err := db.QueryRow(t.Context(), `SELECT submission_user_id IS NOT NULL OR submission_end_user_id IS NOT NULL FROM human_input_forms WHERE id=$1 AND tenant_id=$2`, id, h.Tenant).Scan(&attributed); err != nil || attributed {
		t.Fatal(attributed, err)
	}
	pgtest.Exec(t, db, "UPDATE apps SET enable_site=true WHERE id=$1", h.app)
	h.token = token
	frames = h.stream("GET", endpoint+"&continue_on_pause=true", nil)
	last = frames[len(frames)-1]
	if last["event"] != "workflow_finished" || last["data"].(obj)["outputs"].(obj)["answer"] != "Info 已处理" {
		t.Fatal(last)
	}
}

func TestWebFormRateLimit(t *testing.T) {
	h := shareHost(t, `{"nodes":[]}`)
	h.token = ""
	for range 30 {
		h.web("GET", "form/human_input/unknown", nil, 404)
	}
	if v := h.web("GET", "form/human_input/other", nil, 429); v["code"] != "web_form_rate_limit_exceeded" {
		t.Fatal(v)
	}
	h.web("POST", "form/human_input/unknown", obj{"action": "ok", "inputs": obj{}}, 404)
}
