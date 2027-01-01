package transport_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type externalCallHost struct {
	*fixture
	flows  *workflow.Service
	parent run.CallParent
	target run.CallTarget
	worker execution.CallWorker
}

func newExternalCallHost(t *testing.T, handler http.HandlerFunc) *externalCallHost {
	t.Helper()
	ctx := t.Context()
	f, s, req := externalHost(t, handler)
	s.ExternalCalls = f.apps
	f.apps.ExternalCallGrant = s.ExternalCallGrant
	var agent string
	if err := f.db.QueryRow(ctx, "SELECT agent_id::text FROM external_agent_heads WHERE tenant_id=$1", f.tenant).Scan(&agent); err != nil {
		t.Fatal(err)
	}
	parentID, attempt := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_has_model)
 VALUES($1,$2,'Caller','','','workflow_only','workflow',false)`, parentID, f.tenant)
	owner := run.RunOwner{Tenant: f.tenant, App: req.Target.App, Role: "account", User: f.account, Mode: "workflow", Workflow: uuid.NewString()}
	session := run.AgentSession{Agent: parentID, SnapshotID: uuid.NewString(), Scope: run.AgentScope{Owner: owner, Node: "caller", Execution: attempt}}
	soul := run.AgentSoul{Calls: []map[string]any{{"kind": "external", "agent_id": agent}}}
	p, err := run.NewCallParent(session, soul, "debugger", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err = s.Runs.RegisterCallParent(ctx, p, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	p, err = s.Runs.BindCallRun(ctx, p.ID, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	return &externalCallHost{fixture: f, flows: s, parent: p, target: p.Config.Targets[0], worker: execution.CallWorker{
		Queue: s.Runs, Runtime: s, External: f.apps, Lease: time.Minute, Retry: time.Second}}
}

func (h *externalCallHost) submit(text, previous string) string {
	h.t.Helper()
	ctx := h.t.Context()
	request := run.CallRequest{Target: h.target, Input: text, Previous: previous, Key: uuid.NewString()}
	receipt, err := h.flows.SubmitCall(ctx, h.parent, request)
	if err != nil {
		h.t.Fatal("admission", err)
	}
	if clone, e := h.flows.SubmitCall(ctx, h.parent, request); e != nil || clone.ID != receipt.ID {
		h.t.Fatal("idempotent call", e)
	}
	return receipt.ID
}

func (h *externalCallHost) turn(id string) run.CallRecord {
	h.t.Helper()
	ctx := h.t.Context()
	pgtest.Exec(h.t, h.db, "UPDATE go_agent_call_jobs SET due_at=now() WHERE call_id=$1", id)
	if err := h.worker.RunOnce(ctx, id); err != nil {
		h.t.Fatal("worker", err)
	}
	r, _, err := h.flows.Runs.QueryCall(ctx, h.parent, id, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalAgentCallDispatch(t *testing.T) {
	var sent atomic.Int32
	h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Message struct{ Parts []map[string]any }
		}
		if r.URL.Path != "/api/message:send" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Message.Parts) != 1 || body.Message.Parts[0]["text"] != "请查进度" {
			t.Errorf("unexpected call %s %v", r.URL.Path, body)
		}
		sent.Add(1)
		w.Header().Set("Content-Type", "application/a2a+json")
		fmt.Fprint(w, `{"message":{"messageId":"m","role":"ROLE_AGENT","contextId":"remote","parts":[{"text":"ready"},{"data":{"count":2,"token":"drop"}}],"metadata":{"usage":{"totalTokens":11}}}}`)
	})
	ctx := t.Context()
	r, err := h.flows.Runs.CallRelease(ctx, h.parent, h.target, "")
	if err != nil || r.ExternalCard == nil || r.SupportsFiles() {
		t.Fatal("candidate", err)
	}
	layer, _ := run.CallLayer("cap", false, []run.CallRelease{r})
	card := layer.Config["candidates"].([]any)[0].(map[string]any)
	if card["target_kind"] != "external" || card["target_id"] != h.target.ID || card["version_id"] != r.Snapshot || card["url"] != nil {
		t.Fatal("invalid runtime card")
	}
	if _, err = h.flows.SubmitCall(ctx, h.parent, run.CallRequest{Target: h.target, Key: "material", Input: "task", Materials: []string{uuid.NewString()}}); !errors.Is(err, run.CallError("external_material_policy_unavailable")) {
		t.Fatal("material accepted", err)
	}
	id := h.submit("请查进度", "")
	if state := h.turn(id); state.Status != "running" || state.Snapshot != r.Snapshot || state.Execution != id || sent.Load() != 0 {
		t.Fatalf("registration %s %s %s", state.Status, state.Reason, state.Execution)
	}
	runExternal(h.fixture)
	result := h.turn(id)
	var output struct {
		Text string
		Data []map[string]any
	}
	if result.Status != "succeeded" || json.Unmarshal(result.Output, &output) != nil || output.Text != "ready" || len(output.Data) != 1 || output.Data[0]["count"] != 2.0 || output.Data[0]["token"] != nil {
		t.Fatalf("terminal %s %s %s", result.Status, result.Reason, result.Output)
	}
	if _, err := h.flows.SubmitCall(ctx, h.parent, run.CallRequest{Target: h.target, Key: "invalid", Input: "next", Previous: id}); !errors.Is(err, run.CallError("external_context_unavailable")) {
		t.Fatal("direct message granted a task context", err)
	}
	if h.turn(id).Status != "succeeded" || sent.Load() != 1 {
		t.Fatal("duplicate submission")
	}
}

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalAgentCallLifecycle(t *testing.T) {
	var sends, polls, cancels atomic.Int32
	h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/a2a+json")
		switch r.URL.Path {
		case "/api/message:send":
			n := sends.Add(1)
			var body struct {
				Message struct {
					ContextID string
					TaskID    string
				}
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || n == 1 && body.Message.ContextID != "" || n == 2 && body.Message.ContextID != "ctx" || body.Message.TaskID != "" {
				t.Errorf("carried context %d %v", n, body)
			}
			fmt.Fprintf(w, `{"task":{"id":"remote%d","contextId":"ctx","status":{"state":"TASK_STATE_WORKING"}}}`, n)
		case "/api/tasks/remote1":
			polls.Add(1)
			fmt.Fprint(w, `{"id":"remote1","contextId":"ctx","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"answer","parts":[{"text":"first"}]}]}`)
		case "/api/tasks/remote2:cancel":
			cancels.Add(1)
			fmt.Fprint(w, `{"id":"remote2","contextId":"ctx","status":{"state":"TASK_STATE_CANCELED"}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	})
	ctx := t.Context()
	first := h.submit("first", "")
	h.turn(first)
	runExternal(h.fixture)
	if h.turn(first).Status != "running" {
		t.Fatal("lost running state")
	}
	pgtest.Exec(t, h.db, "UPDATE external_agent_commands SET next_run_at=now() WHERE invocation_id=$1", first)
	runExternal(h.fixture)
	one := h.turn(first)
	if one.Status != "succeeded" || string(one.Output) != `"first"` {
		t.Fatal("first", one.Status, one.Reason)
	}
	received, err := h.flows.Runs.WaitCall(ctx, h.parent, first, 0, nil)
	if err != nil || received.Token == "" || received.Status != "succeeded" {
		t.Fatal("result receipt", received.Kind, received.Status, err)
	}
	second := h.submit("next", first)
	two := h.turn(second)
	if two.Context != one.Context || two.Snapshot != one.Snapshot || two.Status != "running" {
		t.Fatal("continuation", two.Status, two.Reason)
	}
	runExternal(h.fixture)
	if err = h.flows.Runs.StopCall(ctx, h.parent, second, "parent_stop_requested"); err != nil {
		t.Fatal(err)
	}
	if r := h.turn(second); r.CancelDispatched.IsZero() {
		t.Fatal("cancel was not queued", r.Status, r.Reason)
	}
	runExternal(h.fixture)
	if r := h.turn(second); r.Status != "stopped" || r.StopSource != "a2a_task_state" || r.StopConfirmed.IsZero() {
		t.Fatal("stop", r.Status, r.Reason)
	}
	if sends.Load() != 2 || polls.Load() != 1 || cancels.Load() != 1 {
		t.Fatalf("unexpected sends=%d polls=%d cancels=%d", sends.Load(), polls.Load(), cancels.Load())
	}
	if _, err := h.flows.SubmitCall(ctx, h.parent, run.CallRequest{Target: h.target, Key: "stale", Input: "repeat", Previous: first}); !errors.Is(err, run.CallError("external_context_stale")) {
		t.Fatal("stale context reused", err)
	}
	if r := h.turn(first); string(r.Output) != `"first"` {
		t.Fatal("continuation overwrote first result")
	}
}

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalAgentCallFences(t *testing.T) {
	for _, mode := range []string{"abandoned-permit", "abandoned-send", "stopped", "disabled", "revoked", "files", "off"} {
		t.Run(mode, func(t *testing.T) {
			h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected send") })
			ctx := t.Context()
			text := "no send"
			if mode == "files" {
				text = "call-file:unowned"
			}
			id := h.submit(text, "")
			var r run.CallRecord
			switch mode {
			case "abandoned-permit":
				w, err := h.flows.Runs.InspectCall(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				d := h.flows.DecideCall(ctx, w)
				d.Lease, d.Retry = time.Minute, time.Second
				claim, err := h.flows.Runs.ClaimCall(ctx, w, d)
				if err != nil || claim.Token == "" {
					t.Fatal("claim", err)
				}
				pgtest.Exec(t, h.db, "UPDATE agent_calls SET dispatch_lease_until=now()-interval '1 minute' WHERE id=$1", id)
				r = h.turn(id)
			case "files":
				r = h.turn(id)
			case "off":
				h.auth.Config.ExternalAgents.Enabled = false
				r = h.turn(id)
			default:
				h.turn(id)
				switch mode {
				case "abandoned-send":
					claimExternal(h.fixture)
					pgtest.Exec(t, h.db, "UPDATE external_agent_commands SET lease_until=now()-interval '1 second' WHERE invocation_id=$1", id)
				case "stopped":
					if err := h.flows.Runs.StopCall(ctx, h.parent, id, "parent_stop_requested"); err != nil {
						t.Fatal(err)
					}
				case "disabled":
					pgtest.Exec(t, h.db, "UPDATE external_agent_heads SET enabled=false WHERE agent_id=$1", h.target.ID)
				case "revoked":
					pgtest.Exec(t, h.db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2", h.tenant, h.account)
				}
				c, err := h.store.ClaimExternal(ctx, time.Now().UTC().Add(time.Second), time.Minute, false, externalCapacity(h.fixture))
				if err != nil {
					t.Fatal(err)
				}
				if c != nil {
					if err = h.apps.ExecuteExternal(ctx, c); err != nil {
						t.Fatal(err)
					}
				}
				r = h.turn(id)
			}
			want := map[string]string{"abandoned-permit": "not_executed", "abandoned-send": "outcome_unknown", "stopped": "stopped", "disabled": "failed", "revoked": "failed", "files": "not_executed", "off": "not_executed"}[mode]
			if r.Status != want {
				t.Errorf("status=%s reason=%s want %s", r.Status, r.Reason, want)
			}
		})
	}
}

func TestExternalAgentCallTaskOwner(t *testing.T) {
	h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/a2a+json")
		fmt.Fprint(w, `{"task":{"id":"same","contextId":"ctx","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"reply","parts":[{"text":"first only"}]}]}}`)
	})
	for i := range 2 {
		id := h.submit("probe", "")
		h.turn(id)
		runExternal(h.fixture)
		r := h.turn(id)
		if i == 0 && r.Status != "succeeded" || i == 1 && (r.Status != "outcome_unknown" || len(r.Output) > 0) {
			t.Fatalf("unexpected correlation %d %s", i, r.Status)
		}
	}
}
