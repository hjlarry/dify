package acceptance_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestLogExportJourney(t *testing.T) {
	type mail struct {
		To            []string
		HTML, Subject string
	}
	delivered := make(chan mail, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var letter mail
		if r.URL.Path != "/emails" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&letter) != nil || uuid.Validate(r.Header.Get("Idempotency-Key")) != nil {
			t.Error("unexpected mail request")
			w.WriteHeader(400)
			return
		}
		select {
		case delivered <- letter:
		default:
			t.Error("duplicate delivery")
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	m := monitorSetup(t, "MAIL_TYPE=resend", "RESEND_API_URL="+srv.URL, "RESEND_API_KEY=local", "MAIL_DEFAULT_SEND_FROM=Dify <test@example.org>")
	_, run := m.addMonitorHistory()
	chat := m.JSON("POST", "apps", object{"mode": "chat", "name": "Export chat"}, 201)["id"].(string)
	conv := uuid.NewString()
	m.exec(`INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
 VALUES($1,$2,$3,$4,'web-app','account',$5)`, m.Tenant, m.flow, m.workflow, run, m.Account)
	m.exec(`UPDATE workflow_runs SET inputs='{"sys.user_id":"hidden","topic":"export"}',outputs='{"answer":"workflow output"}' WHERE id=$1`, run)
	m.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_account_id)
 VALUES($1,$2,'chat','Transcript','{}','normal','console',$3)`, conv, chat, m.Account)
	m.exec(`INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source)
 VALUES($1,$2,'{}','hello, world','[]',0,'answer 中文',0,'USD','console')`, chat, conv)
	type request struct {
		kind, target, path string
		filters            object
		rows               int
		expected           string
	}
	jobs := []request{
		{"conversation", chat, "apps/" + chat + "/conversation-log-exports", object{"keyword": "hello", "estimated_rows": 1}, 1, "answer 中文"},
		{"workflow", m.flow, "apps/" + m.flow + "/workflow-log-exports", object{"status": "succeeded"}, 1, "workflow output"},
		{"agent", m.agent, "agent/" + m.agent + "/log-exports", object{"sources": []string{"webapp", "workflow"}}, 6, "delegate"},
	}
	ids := map[string]string{}
	for _, job := range jobs {
		task := m.JSON("POST", job.path, job.filters, 202)
		ids[job.kind] = task["task_id"].(string)
		if task["status"] != "pending" {
			t.Fatal(task)
		}
	}
	notify := func(job request, enabled bool, want string) {
		t.Helper()
		path := job.path + "/" + ids[job.kind]
		if got := m.JSON("PUT", path, object{"enabled": enabled}, 200); got["email_notification"] != want {
			t.Fatal(got)
		}
		if got := m.JSON("GET", path, nil, 200); got["email_notification"] != want {
			t.Fatal(got)
		}
	}
	notify(jobs[0], true, "waiting")
	notify(jobs[1], true, "waiting")
	notify(jobs[1], false, "off")
	// Recover a writer whose lease expired after it had started writing.
	key := "conversation_log_export:{" + m.Tenant + "}:" + chat + ":" + ids["conversation"]
	read := func() object {
		t.Helper()
		raw, err := m.cache.Get(key)
		var data object
		if err != nil || json.Unmarshal([]byte(raw), &data) != nil {
			t.Fatal(err)
		}
		return data
	}
	state := read()
	state["status"], state["attempt"], state["progress"] = "processing", 1, object{"stage": "writing", "rows_written": 99}
	data, _ := json.Marshal(state)
	if err := m.cache.Set(key, string(data)); err != nil {
		t.Fatal(err)
	}
	stop := m.start("worker")
	for _, job := range jobs {
		id := ids[job.kind]
		m.await("ready "+job.kind, func() bool {
			task := m.JSON("GET", job.path+"/latest", nil, 200)["task"].(object)
			if task["task_id"] != id || task["status"] == "failed" {
				t.Fatal(job.kind, task)
			}
			if task["status"] != "ready" {
				return false
			}
			p := task["progress"].(object)
			if p["rows_written"] != float64(job.rows) || p["stage"] != "uploading" {
				t.Fatal(task)
			}
			return true
		})
	}
	notify(jobs[2], true, "queued")
	notify(jobs[2], true, "queued")
	notify(jobs[0], false, "queued")
	m.await("mail for two exports", func() bool { return len(delivered) >= 2 })
	stop()
	if len(delivered) != 2 {
		t.Fatal(len(delivered))
	}
	want := map[string]bool{}
	for _, job := range []request{jobs[0], jobs[2]} {
		want[m.URL+"/log-exports/"+m.Tenant+"/"+job.kind+"/"+job.target+"/"+ids[job.kind]] = true
	}
	for range 2 {
		letter := <-delivered
		if len(letter.To) != 1 || letter.Subject == "" || strings.Contains(letter.HTML, "/files/log-exports/") {
			t.Fatal(letter.Subject)
		}
		for path := range want {
			if strings.Contains(letter.HTML, path) {
				delete(want, path)
			}
		}
	}
	if len(want) > 0 {
		t.Fatal("missing notification", want)
	}
	if final := read(); final["attempt"] != 2.0 || !strings.HasSuffix(final["storage_key"].(string), "/2.csv") {
		t.Fatal(final)
	}
	scope := "?workspace_id=" + m.Tenant + "&account_id=" + m.Account
	results := "workspaces/current/log-exports/results"
	if page := m.JSON("GET", results+scope, nil, 200); len(page["results"].([]any)) != 3 || page["has_active"] != false {
		t.Fatal(page)
	}
	for _, job := range jobs {
		id := ids[job.kind]
		link := m.JSON("POST", job.path+"/"+id+"/download-url", nil, 200)["download_url"].(string)
		if !strings.HasPrefix(link, "/files/log-exports/") {
			t.Fatal(link)
		}
		req, err := http.NewRequestWithContext(t.Context(), "GET", m.URL+link, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != 200 || !bytes.HasPrefix(raw, []byte("\ufeff")) || !bytes.Contains(raw, []byte(job.expected)) || bytes.Contains(raw, []byte("sys.user_id")) {
			t.Fatal(job.kind, res.StatusCode, err, string(raw))
		}
		records, err := csv.NewReader(bytes.NewReader(raw[3:])).ReadAll()
		if err != nil || len(records) != job.rows+1 {
			t.Fatal(records, err)
		}
		m.JSON("DELETE", results+"/"+job.kind+"/"+job.target+"/"+id+scope, nil, 204)
	}
	if page := m.JSON("GET", results+scope, nil, 200); len(page["results"].([]any)) != 0 {
		t.Fatal(page)
	}
}
