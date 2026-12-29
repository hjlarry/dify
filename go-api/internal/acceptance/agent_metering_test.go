package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSandboxMeteringAPI(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=local-key")
	const base = "/inner/api/agent/sandbox-usage/"
	const state = "state?project_id=proj"
	const activation = "2026-05-01T00:00:00Z"
	call := func(path string, b any, status int, code string) object {
		t.Helper()
		method := "GET"
		if b != nil {
			method = "POST"
		}
		raw, _ := d.service("", method, base+path, b, status, map[string]string{"X-Inner-Api-Key": "local-key"})
		var got object
		if err := json.Unmarshal(raw, &got); err != nil || code != "" && got["code"] != code {
			t.Fatal(string(raw), err)
		}
		return got
	}
	valid := object{"id": "a", "type": "sandbox.lifecycle.created", "source": "provider", "payload": object{
		"id": "a", "version": "v2", "type": "sandbox.lifecycle.created", "sandbox_team_id": "proj", "sandbox_id": "s", "sandbox_execution_id": "x", "timestamp": activation}}
	body := func(items ...object) object { return object{"project_id": "proj", "events": items} }
	stop := d.start("api")
	d.service("", "GET", base+state, nil, 404)
	d.service("", "POST", base+"events", body(valid), 404, map[string]string{"X-Inner-Api-Key": "wrong"})
	if got := call(state, nil, 200, ""); got["enabled"] != false || got["started_at"] != nil || got["checkpoint_at"] != nil || got["project_id"] != "proj" || got["diagnostics"].(object)["open_executions"] != float64(0) {
		t.Fatal(got)
	}
	call("events", body(valid), 503, "sandbox_metering_disabled")
	stop()
	d.env = append(d.env, "AGENT_SANDBOX_METERING_ENABLED=true", "AGENT_SANDBOX_METERING_PROJECT_ID= proj ", "AGENT_SANDBOX_METERING_START_AT="+activation)
	stop = d.start("api")
	for _, q := range []string{"state", "state?project_id=", state + "&extra=1"} {
		call(q, nil, 400, "sandbox_usage_invalid_request")
	}
	call("state?project_id=other", nil, 403, "sandbox_metering_project_not_allowed")
	invalid := object{"id": "private", "source": "application", "type": "private", "payload": object{}}
	call("events", body(valid, invalid), 400, "unsupported_application_event")
	call("events", body(), 400, "sandbox_usage_invalid_request")
	bad := body(valid)
	bad["token"] = "unexpected"
	call("events", bad, 400, "sandbox_usage_invalid_request")
	tooMany := make([]object, 101)
	for i := range tooMany {
		tooMany[i] = valid
	}
	call("events", body(tooMany...), 400, "sandbox_usage_invalid_request")
	invalid["operation_id"] = "not accepted"
	call("events", body(invalid), 400, "sandbox_usage_invalid_request")
	call("events", object{"oversized": strings.Repeat("x", 1<<20)}, 413, "request_entity_too_large")
	var n int
	if err := pg.QueryRow(t.Context(), "SELECT count(*) FROM agent_sandbox_usage_events").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	got := call("events", body(valid, valid), 200, "")
	if len(got) != 4 || got["accepted"] != float64(1) || got["duplicates"] != float64(1) || got["ignored"] != float64(0) || got["conflicts"] != float64(0) {
		t.Fatal(got)
	}
	got = call(state, nil, 200, "")
	diag := got["diagnostics"].(object)
	if len(got) != 6 || got["enabled"] != true || got["started_at"] != activation || diag["open_executions"] != float64(1) || diag["unattributed_executions"] != float64(1) || diag["conflict_events"] != float64(0) {
		t.Fatal(got)
	}
	stop()
	d.env = append(d.env, "AGENT_SANDBOX_METERING_START_AT=2026-05-02T00:00:00Z")
	stop = d.start("api")
	call(state, nil, 409, "sandbox_metering_start_is_immutable")
	call("events", body(valid), 409, "sandbox_metering_start_is_immutable")
	stop()
	d.env = append(d.env, "AGENT_SANDBOX_METERING_START_AT=invalid")
	stop = d.start("api")
	call(state, nil, 503, "sandbox_metering_start_not_configured")
	stop()
}
