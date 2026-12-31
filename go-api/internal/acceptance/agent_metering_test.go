package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

func TestSandboxMeteringWorkers(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	var scans, active atomic.Int32
	var reported atomic.Bool
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if active.Add(1) != 1 {
			t.Error("overlapping collector requests")
		}
		defer active.Add(-1)
		var b object
		if r.Method != "POST" || r.URL.Path != "/internal/e2b/usage/collect" || r.Header.Get("Authorization") != "Bearer collector" ||
			json.NewDecoder(r.Body).Decode(&b) != nil || len(b) != 1 || b["project_id"] != "proj" {
			t.Error(r.URL, b)
			w.WriteHeader(400)
			return
		}
		// Both workers may still be running when the next interval starts.
		// Verify one claim per request, independently of shutdown latency.
		var slots int32
		for _, key := range d.cache.Keys() {
			if strings.HasPrefix(key, "go:agent:sandbox-usage:proj:") {
				slots++
			}
		}
		n := scans.Add(1)
		if n != slots {
			t.Errorf("%d collector requests for %d claimed slots", n, slots)
		}
		if n == 1 {
			// Hold the first scan past the next tick in both worker processes.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(1500 * time.Millisecond):
			}
			_ = json.NewEncoder(w).Encode(object{"completed": false})
			return
		}
		// The fixture has a single checkpoint to publish. Later scans have
		// no new events and must not start another POST during teardown.
		if reported.Load() {
			_ = json.NewEncoder(w).Encode(object{"completed": true})
			return
		}
		if n != 2 {
			t.Errorf("expected checkpoint on the first retry, got scan %d", n)
		}
		const event = `{"project_id":"proj","events":[{"id":"tick","type":"collector_checkpoint","source":"application",
            "payload":{"window_start":"2026-05-01T00:00:00Z","window_end":"2026-05-02T00:00:00Z",
            "scan_started_at":"2026-05-02T01:00:00Z","completed":true,"mode":"full","pages":1,"events":0}}]}`
		req, err := http.NewRequestWithContext(r.Context(), "POST", d.URL+"/inner/api/agent/sandbox-usage/events", strings.NewReader(event))
		if err != nil {
			t.Error(err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Inner-Api-Key", "inner-test")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != 200 {
			t.Error(res.Status)
			return
		}
		_ = json.NewEncoder(w).Encode(object{"completed": true, "extra": "ignored"})
		reported.Store(true)
	}))
	defer collector.Close()
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=inner-test", "AGENT_SANDBOX_METERING_ENABLED=true", "AGENT_SANDBOX_METERING_PROJECT_ID=proj",
		"AGENT_SANDBOX_METERING_START_AT=2026-05-01T00:00:00Z", "AGENT_SANDBOX_METERING_INTERVAL_SECONDS=1", "AGENT_BACKEND_BASE_URL="+collector.URL,
		"AGENT_BACKEND_API_TOKEN=collector")
	stopAPI := d.start("api")
	stopA, stopB := d.start("worker"), d.start("worker")
	d.await("collection retry and committed checkpoint", reported.Load)
	stopA()
	stopB()
	data, _ := d.service("", "GET", "/inner/api/agent/sandbox-usage/state?project_id=proj", nil, 200, map[string]string{"X-Inner-Api-Key": "inner-test"})
	var state object
	if json.Unmarshal(data, &state) != nil || state["full_scan_at"] != "2026-05-02T00:00:00Z" || state["checkpoint_at"] != state["full_scan_at"] {
		t.Fatal(string(data))
	}
	stopAPI()
}
