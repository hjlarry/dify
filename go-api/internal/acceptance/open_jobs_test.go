package acceptance_test

import (
	"encoding/json"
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
