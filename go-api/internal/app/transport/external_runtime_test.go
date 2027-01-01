package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func externalRuntime(f *fixture, handler http.HandlerFunc) string {
	peer := enableExternal(f, handler)
	f.apps.ExternalFiles.Preview = crypto.Preview{Secret: "test-preview", Timeout: 5 * time.Minute}
	id := externalFixture(f, "Remote", true)
	pgtest.Exec(f.t, f.db, `UPDATE external_agent_connection_revisions SET endpoint=$1,interface_url=$1||'/api',
 auth_type='none',credential_ciphertext=NULL,agent_card='{"defaultInputModes":["text/*","image/*"]}' WHERE agent_id=$2`, peer.URL, id)
	return "/external-agents/" + id
}

func externalCapacity(f *fixture) domain.ExternalCapacity {
	l := f.auth.Config.ExternalAgents.Limits
	return domain.ExternalCapacity{WorkspaceConcurrency: l.WorkspaceConcurrency, EndpointConcurrency: l.EndpointConcurrency, QueryDefer: l.QueryDefer, CancelWindow: l.CancelWindow}
}

func claimExternal(f *fixture) *domain.ExternalCommand {
	f.t.Helper()
	c, err := f.store.ClaimExternal(f.t.Context(), time.Now().UTC().Add(time.Second), time.Minute, false, externalCapacity(f))
	if err != nil || c == nil {
		f.t.Fatalf("claim: %v, command %v", err, c)
	}
	return c
}

func runExternal(f *fixture) {
	f.t.Helper()
	if err := f.apps.ExecuteExternal(f.t.Context(), claimExternal(f)); err != nil {
		f.t.Fatal(err)
	}
}

const startExternalBody = `{"task_text":"hello","page_session_id":"page-1","expected_generation":1,"idempotency_key":"request-1"}`

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalDispatchAndRecovery(t *testing.T) {
	f := setup(t)
	var sent atomic.Int32
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/message:send" {
			t.Error(r.Method, r.URL.Path)
		}
		var body struct {
			Message struct {
				MessageID, Role string
				Parts           []map[string]any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Message.MessageID == "" || body.Message.Role != "ROLE_USER" || body.Message.Parts[0]["text"] != "hello" {
			t.Error("request", err, body)
		}
		sent.Add(1)
		w.Header().Set("Content-Type", "application/a2a+json")
		fmt.Fprint(w, `{"message":{"messageId":"answer","role":"ROLE_AGENT","contextId":"context","parts":[{"text":"Hi "},{"text":"there"}],"metadata":{"usage":{"totalTokens":13}}}}`)
	}) + "/tests"
	start := f.call("POST", path, startExternalBody, 202)
	id := start["invocation_id"].(string)
	if start["state"] != "waiting" || start["statistics"].(map[string]any)["attempt_count"] != float64(0) {
		t.Fatal(start)
	}
	if repeat := f.call("POST", path, startExternalBody, 202); repeat["invocation_id"] != id {
		t.Fatal(repeat)
	}
	f.call("POST", path, strings.ReplaceAll(startExternalBody, "hello", "other"), 409)
	runExternal(f)
	result := f.call("GET", path+"/"+id, "", 200)
	if result["state"] != "succeeded" || result["outputs"].(map[string]any)["text"] != "Hi there" || result["statistics"].(map[string]any)["total_tokens"] != float64(13) {
		t.Fatal(result)
	}
	again := f.call("POST", path, startExternalBody, 202)
	if again["state"] != "succeeded" || sent.Load() != 1 {
		t.Fatal(again)
	}
	// The first worker durably claimed the request. Lose that worker and let
	// the lease expire before acknowledging anything from the peer.
	second := f.call("POST", path, strings.ReplaceAll(startExternalBody, "request-1", "other"), 202)
	abandoned := claimExternal(f)
	if abandoned.Run.Submission != "send_started" {
		t.Fatal(abandoned)
	}
	if c, err := f.store.ClaimExternal(t.Context(), time.Now().UTC().Add(3*time.Minute), time.Minute, false, externalCapacity(f)); err != nil || c != nil {
		t.Fatal(c, err)
	}
	lost := f.call("GET", path+"/"+second["invocation_id"].(string), "", 200)
	if lost["state"] != "failed" || lost["metadata"].(map[string]any)["submission_state"] != "submission_unknown" || sent.Load() != 1 {
		t.Fatal(lost)
	}
	if err := f.store.FinishExternal(t.Context(), abandoned); err != nil {
		t.Fatal(err)
	}
}

func TestExternalPollAndCancel(t *testing.T) {
	f := setup(t)
	var sends, queries, cancels atomic.Int32
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/message:send":
			sends.Add(1)
			fmt.Fprint(w, `{"task":{"id":"xyz","status":{"state":"TASK_STATE_WORKING"}}}`)
		case "/api/tasks/xyz":
			queries.Add(1)
			fmt.Fprint(w, `{"id":"xyz","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"answer","parts":[{"data":{"price":3.5}}]}]}`)
		case "/api/tasks/xyz:cancel":
			cancels.Add(1)
			fmt.Fprint(w, `{"id":"xyz","status":{"state":"TASK_STATE_CANCELED"}}`)
		default:
			t.Error(r.URL.Path)
		}
	}) + "/tests"
	raw := strings.TrimSuffix(startExternalBody, "}") + `,"outputs":[{"name":"price","kind":"number"}]}`
	id := f.call("POST", path, raw, 202)["invocation_id"].(string)
	runExternal(f)
	pgtest.Exec(t, f.db, "UPDATE external_agent_commands SET next_run_at=now() WHERE invocation_id=$1", id)
	runExternal(f)
	result := f.call("GET", path+"/"+id, "", 200)
	if result["state"] != "succeeded" || result["outputs"].(map[string]any)["price"] != 3.5 || result["statistics"].(map[string]any)["total_tokens"] != nil {
		t.Fatal(result)
	}
	id = f.call("POST", path, strings.ReplaceAll(raw, "request-1", "second"), 202)["invocation_id"].(string)
	runExternal(f)
	f.call("POST", path+"/"+id+"/cancel", "{}", 202)
	runExternal(f)
	result = f.call("GET", path+"/"+id, "", 200)
	if result["state"] != "ended" || result["metadata"].(map[string]any)["cancellation_state"] != "confirmed" || sends.Load() != 2 || queries.Load() != 1 || cancels.Load() != 1 {
		t.Fatal(result)
	}
	third := f.call("POST", path, strings.ReplaceAll(raw, "request-1", "third"), 202)["invocation_id"].(string)
	f.call("POST", path+"/"+third+"/cancel", "{}", 202)
	if doc := f.call("GET", path+"/"+third, "", 200); doc["state"] != "stopped" {
		t.Fatal(doc)
	}
}

func TestExternalFilePreview(t *testing.T) {
	f := setup(t)
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/file.txt" {
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "example")
			return
		}
		var body struct {
			Message struct{ Parts []map[string]any }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Message.Parts) != 2 || body.Message.Parts[1]["raw"] != "ZXhhbXBsZQ==" {
			t.Error("missing input file", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"message":{"messageId":"response","role":"ROLE_AGENT","contextId":"context","parts":[{"raw":"YW5zd2Vy","mediaType":"text/plain","filename":"answer.txt"}]}}`)
	})
	var endpoint string
	if err := f.db.QueryRow(t.Context(), "SELECT endpoint FROM external_agent_connection_revisions WHERE tenant_id=$1", f.tenant).Scan(&endpoint); err != nil {
		t.Fatal(err)
	}
	page := `{"page_session_id":"page-1","url":"` + endpoint + `/file.txt"}`
	f.auth.Config.ExternalAgents.Limits.Files.Count = 1
	upload := f.call("POST", path+"/test-files/paste-link", page, 201)
	f.call("POST", path+"/test-files/paste-link", page, 409)
	lease := upload["lease_id"].(string)
	tooMany := strings.TrimSuffix(startExternalBody, "}") + fmt.Sprintf(`,"input_lease_ids":[%q,%q]}`, lease, lease)
	f.call("POST", path+"/tests", tooMany, 409)
	verify := func(raw string) bool {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		id := strings.Split(u.Path, "/")[2]
		grant, ok := f.apps.ExternalFiles.Preview.VerifyExternal(id, q.Get("timestamp"), q.Get("nonce"), q.Get("sign"), time.Now())
		return ok && f.apps.ExternalPreview(t.Context(), grant)
	}
	if !verify(upload["url"].(string)) {
		t.Fatal("scoped grant missing")
	}
	f.call("GET", path+"/test-files/"+lease+"/access?page_session_id=page-1&expected_generation=2", "", 409)
	f.call("GET", path+"/test-files/"+lease+"/access?page_session_id=other&expected_generation=1", "", 404)
	id := f.call("POST", path+"/tests", strings.TrimSuffix(startExternalBody, "}")+`,"input_lease_ids":["`+lease+`"]}`, 202)["invocation_id"].(string)
	f.call("DELETE", path+"/test-files/"+lease, "", 204)
	runExternal(f)
	result := f.call("GET", path+"/tests/"+id, "", 200)
	if result["state"] != "succeeded" {
		t.Fatal(result)
	}
	output := result["outputs"].(map[string]any)["files"].([]any)[0].(map[string]any)
	if !verify(output["url"].(string)) {
		t.Fatal("output grant missing")
	}
	f.call("POST", "/external-agent-tests/leave-page", `{"page_session_id":"page-1"}`, 202)
	f.call("POST", path+"/test-files/paste-link", page, 409)
	if verify(upload["url"].(string)) || verify(output["url"].(string)) {
		t.Fatal("lease is still readable on a closed page")
	}
}

func TestExternalStreaming(t *testing.T) {
	f := setup(t)
	var sends atomic.Int32
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tasks/known" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"known","contextId":"ctx","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"done","parts":[{"text":"resumed"}]}]}`)
			return
		}
		if r.URL.Path != "/api/message:stream" || r.Header.Get("Accept") != "text/event-stream" {
			t.Error(r.URL.Path, r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keepalive\n\ndata: "+`{"task":{"id":"known","contextId":"ctx","status":{"state":"TASK_STATE_WORKING"}}}`+"\n\n")
		if sends.Add(1) == 2 {
			return
		} // An early EOF leaves the task queryable.
		for _, update := range []string{
			`{"artifactUpdate":{"taskId":"known","contextId":"ctx","artifact":{"artifactId":"a","parts":[{"text":"Hi"}]}}}`,
			`{"artifactUpdate":{"taskId":"known","contextId":"ctx","append":true,"lastChunk":true,"artifact":{"artifactId":"a","parts":[{"text":"!"}]}}}`,
			`{"statusUpdate":{"taskId":"known","contextId":"ctx","status":{"state":"TASK_STATE_COMPLETED"}}}`,
		} {
			fmt.Fprint(w, "data: "+update+"\r\n\r\n")
		}
	}) + "/tests"
	pgtest.Exec(t, f.db, `UPDATE external_agent_connection_revisions SET capabilities='{"streaming":true}' WHERE tenant_id=$1`, f.tenant)
	for i, want := range []string{"Hi!", "resumed"} {
		id := f.call("POST", path, strings.ReplaceAll(startExternalBody, "request-1", fmt.Sprint("stream", i)), 202)["invocation_id"].(string)
		runExternal(f)
		if i > 0 {
			pgtest.Exec(t, f.db, "UPDATE external_agent_commands SET next_run_at=now() WHERE invocation_id=$1", id)
			runExternal(f)
		}
		result := f.call("GET", path+"/"+id, "", 200)
		if result["state"] != "succeeded" || result["outputs"].(map[string]any)["text"] != want || sends.Load() != int32(i+1) {
			t.Fatal(result)
		}
	}
}

func TestExternalTimeout(t *testing.T) {
	f := setup(t)
	var sends, cancels atomic.Int32
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/input.txt":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "example")
		case "/api/message:send":
			var msg struct {
				Message struct{ Parts []map[string]any }
			}
			if err := json.NewDecoder(r.Body).Decode(&msg); err != nil || len(msg.Message.Parts) != 2 || msg.Message.Parts[1]["raw"] != "ZXhhbXBsZQ==" {
				t.Error("retry must preserve exactly one input file", err)
			}
			if sends.Add(1) == 2 {
				fmt.Fprint(w, `{"message":{"messageId":"reply","role":"ROLE_AGENT","contextId":"new","parts":[{"text":"ok"}]}}`)
			} else {
				fmt.Fprint(w, `{"task":{"id":"late","status":{"state":"TASK_STATE_WORKING"}}}`)
			}
		case "/api/tasks/late:cancel":
			if cancels.Add(1) == 1 {
				fmt.Fprint(w, `{"id":"late","status":{"state":"TASK_STATE_CANCELED"}}`)
			} else {
				w.WriteHeader(501)
			}
		default:
			t.Error(r.URL.Path)
		}
	}) + "/tests"
	raw := strings.TrimSuffix(startExternalBody, "}") + `,"policy":{"wait_seconds":60,"on_timeout":"cancel_and_retry","additional_retries":1,"retry_interval_seconds":1}}`
	var endpoint string
	if err := f.db.QueryRow(t.Context(), "SELECT endpoint FROM external_agent_connection_revisions WHERE tenant_id=$1", f.tenant).Scan(&endpoint); err != nil {
		t.Fatal(err)
	}
	input := f.call("POST", strings.TrimSuffix(path, "/tests")+"/test-files/paste-link", `{"page_session_id":"page-1","url":"`+endpoint+`/input.txt"}`, 201)
	raw = strings.TrimSuffix(raw, "}") + fmt.Sprintf(`,"input_lease_ids":[%q]}`, input["lease_id"])
	for i := range 2 {
		id := f.call("POST", path, strings.ReplaceAll(raw, "request-1", fmt.Sprint("timeout-", i)), 202)["invocation_id"].(string)
		runExternal(f)
		pgtest.Exec(t, f.db, `UPDATE external_agent_invocations SET runtime_snapshot=jsonb_set(runtime_snapshot,'{wait_deadline}','"2000-01-01T00:00:00Z"') WHERE id=$1`, id)
		ready := func() {
			pgtest.Exec(t, f.db, `UPDATE external_agent_commands SET next_run_at=now() WHERE tenant_id=$1 AND state='go_ready'`, f.tenant)
			runExternal(f)
		}
		ready() // Timeout requests cancellation.
		ready() // Only confirmed cancellation permits another attempt.
		if i == 0 {
			ready()
			ready()
		}
		doc := f.call("GET", path+"/"+id, "", 200)
		if i == 0 && (doc["state"] != "succeeded" || doc["statistics"].(map[string]any)["attempt_count"] != float64(2)) {
			t.Fatal(doc)
		}
		if i == 1 && (doc["state"] != "ended" || doc["metadata"].(map[string]any)["cancellation_state"] != "unsupported") {
			t.Fatal(doc)
		}
	}
	if cancels.Load() != 2 || sends.Load() != 3 {
		t.Fatal(cancels.Load(), sends.Load())
	}
}

func TestExternalRetention(t *testing.T) {
	f := setup(t)
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"message":{"messageId":"answer","role":"ROLE_AGENT","contextId":"ctx","parts":[{"raw":"YW5zd2Vy","mediaType":"text/plain","filename":"answer.txt"}]}}`)
	}) + "/tests"
	id := f.call("POST", path, startExternalBody, 202)["invocation_id"].(string)
	runExternal(f)
	pgtest.Exec(t, f.db, `UPDATE external_agent_invocations SET test_expires_at=now() WHERE id=$1`, id)
	pgtest.Exec(t, f.db, `UPDATE external_agent_file_leases SET expires_at=now() WHERE invocation_id=$1`, id)
	for range 2 {
		if err := f.apps.MaintainExternal(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var clean bool
	if err := f.db.QueryRow(t.Context(), `SELECT deleted_at IS NOT NULL AND outputs IS NULL AND runtime_snapshot->'parts'='[]' AND NOT EXISTS(SELECT FROM external_agent_file_leases WHERE invocation_id=$1) AND NOT EXISTS(SELECT FROM upload_files WHERE tenant_id=$2 AND name='answer.txt') FROM external_agent_invocations WHERE id=$1`, id, f.tenant).Scan(&clean); err != nil || !clean {
		t.Fatal(err, clean)
	}
	f.call("GET", path+"/"+id, "", 410)
}

func TestExternalInvalidMessage(t *testing.T) {
	f := setup(t)
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"message":{"messageId":"peer-sensitive-value","role":"ROLE_AGENT","parts":[{"text":"private"}]}}`)
	}) + "/tests"
	id := f.call("POST", path, startExternalBody, 202)["invocation_id"].(string)
	runExternal(f)
	doc := f.call("GET", path+"/"+id, "", 200)
	issue, _ := doc["metadata"].(map[string]any)["response_issue"].(map[string]any)
	if doc["state"] != "failed" || issue["code"] != "message_context_id_missing" || issue["source"] != "external_agent_reply" || strings.Contains(fmt.Sprint(doc), "peer-sensitive-value") {
		t.Fatal(doc)
	}
}

func TestExternalQueryCapacity(t *testing.T) {
	f := setup(t)
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			fmt.Fprint(w, `{"id":"task","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"id","parts":[{"text":"ok"}]}]}`)
			return
		}
		fmt.Fprint(w, `{"task":{"id":"task","status":{"state":"TASK_STATE_WORKING"}}}`)
	}) + "/tests"
	f.auth.Config.ExternalAgents.Limits.EndpointConcurrency = 1
	for _, key := range []string{"one", "two"} {
		f.call("POST", path, strings.ReplaceAll(startExternalBody, "request-1", key), 202)
		runExternal(f)
	}
	pgtest.Exec(t, f.db, "UPDATE external_agent_commands SET next_run_at=now() WHERE tenant_id=$1", f.tenant)
	poll := claimExternal(f)
	if c, err := f.store.ClaimExternal(t.Context(), time.Now().UTC().Add(time.Second), time.Minute, false, externalCapacity(f)); err != nil || c != nil {
		t.Fatal(c, err)
	}
	if err := f.apps.ExecuteExternal(t.Context(), poll); err != nil {
		t.Fatal(err)
	}
	if c, err := f.store.ClaimExternal(t.Context(), time.Now().UTC().Add(5*time.Second), time.Minute, false, externalCapacity(f)); err != nil || c == nil || c.ID == poll.ID {
		t.Fatal(c, err)
	}
}

func TestExternalCancellationReceipts(t *testing.T) {
	for _, test := range []struct {
		status int
		state  string
	}{
		{http.StatusConflict, "rejected"},
		{http.StatusNotImplemented, "unsupported"},
		{http.StatusServiceUnavailable, "confirmed"},
	} {
		t.Run(test.state, func(t *testing.T) {
			f := setup(t)
			var sends, cancels, polls atomic.Int32
			path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/a2a+json")
				switch r.URL.Path {
				case "/api/message:send":
					sends.Add(1)
					fmt.Fprint(w, `{"task":{"id":"held","status":{"state":"TASK_STATE_WORKING"}}}`)
				case "/api/tasks/held:cancel":
					cancels.Add(1)
					w.WriteHeader(test.status)
				case "/api/tasks/held":
					polls.Add(1)
					fmt.Fprint(w, `{"id":"held","status":{"state":"TASK_STATE_CANCELED"}}`)
				default:
					t.Error(r.URL.Path)
				}
			}) + "/tests"
			id := f.call("POST", path, startExternalBody, 202)["invocation_id"].(string)
			runExternal(f)
			read := func() map[string]any { return f.call("GET", path+"/"+id, "", 200) }
			f.call("POST", path+"/"+id+"/cancel", "{}", 202)
			runExternal(f)
			if test.status == http.StatusServiceUnavailable {
				if state := read()["metadata"].(map[string]any)["cancellation_state"]; state != "requested" {
					t.Fatalf("ambiguous response ended confirmation prematurely: %v", state)
				}
				pgtest.Exec(t, f.db, "UPDATE external_agent_commands SET next_run_at=now() WHERE invocation_id=$1", id)
				runExternal(f)
				if polls.Load() != 1 {
					t.Fatal("no confirmation read")
				}
			}
			done := read()
			if done["metadata"].(map[string]any)["cancellation_state"] != test.state || done["state"] != "ended" || sends.Load() != 1 || cancels.Load() != 1 {
				t.Fatal(done, sends.Load(), cancels.Load())
			}
			if test.state != "confirmed" && done["error_code"] != "cancellation_"+test.state {
				t.Fatal(done["error_code"])
			}
		})
	}
}

func TestExternalAgentDefaultInputModes(t *testing.T) {
	for _, file := range []bool{true, false} {
		t.Run(fmt.Sprint(file), func(t *testing.T) {
			f := setup(t)
			path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/input.pdf" {
					t.Error("unexpected send", r.URL.Path)
					return
				}
				w.Header().Set("Content-Type", "application/pdf")
				fmt.Fprint(w, "fixture")
			})
			expected, mode := "agent_text_mode_unsupported", "image/png"
			body := startExternalBody
			if file {
				expected, mode = "agent_file_mode_unsupported", "text/plain"
				var url string
				if err := f.db.QueryRow(t.Context(), "SELECT endpoint FROM external_agent_connection_revisions WHERE tenant_id=$1", f.tenant).Scan(&url); err != nil {
					t.Fatal(err)
				}
				upload := f.call("POST", path+"/test-files/paste-link", `{"page_session_id":"page-1","url":"`+url+`/input.pdf"}`, 201)
				body = strings.TrimSuffix(body, "}") + fmt.Sprintf(`,"input_lease_ids":[%q]}`, upload["lease_id"])
			}
			pgtest.Exec(t, f.db, `UPDATE external_agent_connection_revisions SET agent_card=$2::jsonb WHERE tenant_id=$1`, f.tenant, fmt.Sprintf(`{"defaultInputModes":[%q],"skills":[{"inputModes":["application/pdf","text/plain"]}]}`, mode))
			id := f.call("POST", path+"/tests", body, 202)["invocation_id"].(string)
			runExternal(f)
			got := f.call("GET", path+"/tests/"+id, "", 200)
			if got["state"] != "failed" || got["error_code"] != expected {
				t.Fatal(got)
			}
		})
	}
}

func TestExternalRejectsFileDefaultsBeforeDispatch(t *testing.T) {
	f := setup(t)
	path := externalRuntime(f, func(http.ResponseWriter, *http.Request) { t.Error("unexpected dispatch") })
	for _, field := range []string{
		`{"name":"upload","kind":"file","has_default":true,"default":null}`,
		`{"name":"items","kind":"array","item":{"name":"upload","kind":"file"},"has_default":true,"default":[]}`,
		`{"name":"document","kind":"object","children":[{"name":"upload","kind":"file"}],"has_default":true,"default":{}}`,
	} {
		body := strings.TrimSuffix(startExternalBody, "}") + `,"outputs":[` + field + `]}`
		res := f.call("POST", path+"/tests", body, 400)
		if !strings.Contains(fmt.Sprint(res["message"]), "File-valued defaults are not supported") {
			t.Fatal(res)
		}
	}
	var count int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM external_agent_invocations WHERE tenant_id=$1", f.tenant).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestExternalPageLeaveBeforeOutput(t *testing.T) {
	f := setup(t)
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/a2a+json")
		fmt.Fprint(w, `{"message":{"messageId":"response","role":"ROLE_AGENT","contextId":"ctx","parts":[{"raw":"bGF0ZQ==","mediaType":"text/plain","filename":"late.txt"}]}}`)
	})
	invocation := f.call("POST", path+"/tests", startExternalBody, 202)["invocation_id"].(string)
	command := claimExternal(f)
	f.call("POST", "/external-agent-tests/leave-page", `{"page_session_id":"page-1"}`, 202)
	if err := f.apps.ExecuteExternal(t.Context(), command); err != nil {
		t.Fatal(err)
	}
	got := f.call("GET", path+"/tests/"+invocation, "", 200)
	if got["outputs"] != nil || got["error_code"] != "file_scope_expired" || got["metadata"].(map[string]any)["external_task_status"] != "completed" {
		t.Fatal(got)
	}
	var count int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM external_agent_file_leases WHERE invocation_id=$1", invocation).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestExternalInvalidStructuredOutput(t *testing.T) {
	for _, test := range []struct{ text, code string }{
		{`{"text":`, "invalid_structured_output"},
		{`{"text":"one","text":"two"}`, "ambiguous_output"},
		{`[1]`, "invalid_structured_output"},
	} {
		t.Run(test.code, func(t *testing.T) {
			f := setup(t)
			path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"task":{"id":"done","contextId":"context","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"json","parts":[{"text":%q,"mediaType":"application/json"}]}]}}`, test.text)
			})
			id := f.call("POST", path+"/tests", startExternalBody, 202)["invocation_id"].(string)
			runExternal(f)
			result := f.call("GET", path+"/tests/"+id, "", 200)
			if result["error_code"] != test.code || result["outputs"] != nil || result["metadata"].(map[string]any)["external_task_status"] != "completed" {
				t.Fatal(result)
			}
		})
	}
}
