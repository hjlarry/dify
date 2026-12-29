package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenLegacyJobControl(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	_, pat := d.personal(app)
	key := d.appResourceKey(app)
	write := d.openGrant("openapi:write", d.Tenant)
	read := d.openGrant("openapi:read", d.Tenant)
	id, rid := uuid.NewString(), uuid.NewString()
	redisKey := "run_job:" + d.Tenant + ":" + id
	raw, _ := json.Marshal(object{"id": id, "owner": object{"tenant_id": d.Tenant, "app_id": app, "caller_id": d.Account, "caller_role": "account"}, "mode": "workflow", "op": "run.console_app.workflow", "run_id": rid, "started_at": time.Now().UTC().Format("2006-01-02T15:04:05.000000"), "ending": nil, "stop_requested": false, "task_id": nil, "conversation_id": nil, "message_id": nil})
	d.cache.HSet(redisKey, "record", string(raw))
	prefix := openPrefix + "/apps/" + app + "/jobs/"
	wait, stop := prefix+id+":wait?wait_seconds=0", prefix+id+":stop"
	d.json(read, "GET", wait, nil, 403)
	d.json(d.settingsToken(), "GET", wait, nil, 403)
	for _, path := range []string{prefix + "bad:wait", prefix + uuid.NewString() + ":wait"} {
		if got := d.json(pat, "GET", path, nil, 404); got["code"] != "job_not_found" {
			t.Fatal(got)
		}
	}
	for _, value := range []string{"-1", "11", "none"} {
		if got := d.json(pat, "GET", prefix+id+":wait?wait_seconds="+value, nil, 422); got["details"].([]any)[0].(object)["loc"].([]any)[0] != "wait_seconds" {
			t.Fatal(got)
		}
	}
	// A bound resource can use the same app but does not own this job.
	d.json(key, "GET", wait, nil, 404)
	d.json(key, "POST", stop, nil, 404)
	if d.cache.HGet(redisKey, "stop_requested") != "" {
		t.Fatal("wrong owner stopped job")
	}
	got := d.json(write, "GET", wait, nil, 200)
	if got["id"] != id || got["run_id"] != rid || got["status"] != "running" || got["hints"].([]any)[0].(object)["op"] != "wait.job" || got["note"] != nil {
		t.Fatal(got)
	}
	if got = d.json(pat, "POST", stop, nil, 200); got["status"] != "running" || d.cache.HGet(redisKey, "stop_requested") != "true" {
		t.Fatal(got)
	}
	d.cache.HSet(redisKey, "ending", `{"status":"failed","error":null,"failure":"run_not_confirmed"}`)
	if got = d.json(pat, "GET", wait, nil, 200); got["status"] != "failed" || got["error"] != "run start was not confirmed; it may still execute" || len(got["hints"].([]any)) != 0 {
		t.Fatal(got)
	}
	d.cache.FastForward(25 * time.Hour)
	d.json(pat, "GET", wait, nil, 404)
}

func (d *deployment) startJob(key, method, path string, body any, idem, wait string, want int) object {
	d.T.Helper()
	headers := map[string]string{"X-Dify-Stream-Result": "job"}
	if idem != "" {
		headers["Idempotency-Key"] = idem
	}
	if wait != "" {
		headers["X-Dify-Job-Wait-Seconds"] = wait
	}
	raw, _ := d.service(key, method, path, body, want, headers)
	var result object
	if err := json.Unmarshal(raw, &result); err != nil {
		d.T.Fatal(err)
	}
	return result
}

func TestOpenRunJobs(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	d.openModel()
	app, _ := d.publish(graphLLM)
	_, pat := d.personal(app)
	key := d.appResourceKey(app)
	base := openPrefix + "/apps/" + app
	path := base + "/workflow:run"
	invalid := d.startJob(pat, "POST", path, object{}, strings.Repeat("a", 129), "11", 422)
	issues := invalid["details"].([]any)
	if len(issues) != 2 || issues[0].(object)["loc"].([]any)[0] != "X-Dify-Job-Wait-Seconds" || issues[1].(object)["loc"].([]any)[0] != "Idempotency-Key" {
		t.Fatal(issues)
	}
	start := d.startJob(pat, "POST", path, object{}, "run-once", "0", 200)
	id := start["id"].(string)
	rid := start["run_id"].(string)
	if uuid.Validate(id) != nil || uuid.Validate(rid) != nil || id == rid {
		t.Fatal(start)
	}
	result := d.json(pat, "GET", base+"/jobs/"+id+":wait", nil, 200)
	if result["status"] != "succeeded" || result["outputs"].(object)["answer"] != "hello world" || result["answer"] != nil || len(result["hints"].([]any)) != 0 {
		t.Fatal(result)
	}
	stop()
	d.start("api")
	retry := d.startJob(pat, "POST", path, object{"inputs": object{"unused": "value"}}, "run-once", "", 200)
	if retry["id"] != id || retry["run_id"] != rid || retry["status"] != "succeeded" {
		t.Fatal(retry)
	}
	if got := d.startJob(pat, "GET", base+"/runs/"+rid+"/events", nil, "follow", "", 200); got["id"] == id || got["run_id"] != rid || got["status"] != "succeeded" {
		t.Fatal(got)
	}
	if got := d.json(pat, "POST", base+"/jobs/"+id+":stop", nil, 200); got["status"] != "succeeded" {
		t.Fatal(got)
	}
	var count int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM workflow_runs WHERE app_id=$1", app).Scan(&count); err != nil || count != 1 {
		t.Fatal("duplicate dispatch", count, err)
	}
	fromResource := d.startJob(key, "POST", path, object{}, "run-once", "", 200)
	if fromResource["id"] == id || fromResource["run_id"] == rid || fromResource["status"] != "succeeded" {
		t.Fatal(fromResource)
	}
	d.json(pat, "GET", base+"/jobs/"+fromResource["id"].(string)+":wait", nil, 404)
	if res := d.json(key, "GET", base+"/jobs/"+fromResource["id"].(string)+":wait", nil, 200); res["id"] != fromResource["id"] {
		t.Fatal(res)
	}
	// A failed submission must release the key for a corrected request.
	d.startJob(pat, "POST", path, object{"workflow_id": uuid.NewString()}, "retry", "", 404)
	if res := d.startJob(pat, "POST", base+"/draft/workflow:run", object{}, "retry", "", 200); res["status"] != "succeeded" {
		t.Fatal(res)
	}
}
func TestOpenChatJobs(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.start("api")
	d.Login()
	chat := d.openChatApp("chat")
	app := d.openChatApp("advanced-chat")
	_, key := d.personal("")
	body := object{"query": "hello", "inputs": object{"name": "Lee"}, "auto_generate_name": false}
	if res := d.startJob(key, "POST", openPrefix+"/apps/"+chat+"/chat:run", body, "x", "", 422); res["code"] != "job_not_supported" {
		t.Fatal(res)
	}
	base := openPrefix + "/apps/" + app
	for suffix, op := range map[string]string{"/advanced-chat:run": "run.console_app.advanced_chat", "/draft/advanced-chat:run": "test.console_app.advanced_chat"} {
		result := d.startJob(key, "POST", base+suffix, body, op, "", 200)
		if result["status"] != "succeeded" || result["answer"] != "Lee hello (1)" || result["message_id"] == nil || result["conversation_id"] == nil || result["hints"].([]any)[0].(object)["op"] != op {
			t.Fatal(result)
		}
		follow := d.startJob(key, "GET", base+"/runs/"+result["run_id"].(string)+"/events", nil, "", "", 200)
		if follow["answer"] != result["answer"] || follow["message_id"] != result["message_id"] || len(follow["hints"].([]any)) != 0 {
			t.Fatal(follow)
		}
	}
}

func TestOpenPausedJobs(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.start("api")
	d.Login()
	app, _ := d.publish(openApprovalGraph)
	_, pat := d.personal(app)
	base := openPrefix + "/apps/" + app
	body := object{"inputs": object{"text": "review"}}
	paused := d.startJob(pat, "POST", base+"/workflow:run", body, "form", "", 200)
	hints := paused["hints"].([]any)
	if paused["status"] != "paused" || len(hints) != 2 || hints[0].(object)["op"] != "submit.run.form" || hints[1].(object)["op"] != "wait.job" || paused["note"] != nil {
		t.Fatal(paused)
	}
	token := hints[0].(object)["input"].(object)["form_token"].(string)
	job := base + "/jobs/" + paused["id"].(string)
	d.json(pat, "POST", base+"/human-input-forms/"+token+":submit", object{"action": "ok", "inputs": object{"note": "approved"}}, 200)
	result := d.json(pat, "GET", job+":wait", nil, 200)
	if result["status"] != "succeeded" || result["outputs"].(object)["answer"] != "review approved" {
		t.Fatal(result)
	}
	draft := d.startJob(pat, "POST", base+"/draft/workflow:run", body, "draft", "", 200)
	hints = draft["hints"].([]any)
	if draft["status"] != "paused" || len(hints) != 1 || hints[0].(object)["op"] != "wait.job" || draft["note"] == nil {
		t.Fatal(draft)
	}
	job = base + "/jobs/" + draft["id"].(string)
	d.json(pat, "POST", job+":stop", nil, 200)
	if stopped := d.json(pat, "GET", job+":wait", nil, 200); stopped["status"] != "stopped" {
		t.Fatal(stopped)
	}
}
