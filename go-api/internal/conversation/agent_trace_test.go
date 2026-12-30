package conversation_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestNativeAgentTrace(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	agent, version := h.nativeApp(agentSoul)
	h.publishAgent(agent, version, 1)
	requests := h.traceBackend()
	verifyDirectTrace(t, h, agent, requests)
}

func (h *host) enableAgentTrace() {
	h.s.Workflows.Admission.Tracing = h.apps
	h.exec(`UPDATE apps SET tracing='{"enabled":true,"tracing_provider":"langsmith","capture_content":false,"capture_agent":true}' WHERE id=$1`, h.req.App)
	h.exec(`INSERT INTO trace_app_config(app_id,tracing_provider,tracing_config) VALUES($1,'langsmith','{"api_key":"sealed"}')`, h.req.App)
}

func (h *host) traceBackend() <-chan run.AgentRunRequest {
	t := h.t
	h.enableAgentTrace()
	requests := make(chan run.AgentRunRequest, 2)
	backend := uuid.NewString()
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runs":
			var req run.AgentRunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			requests <- req
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: backend, Status: "running"})
		case "/runs/" + backend + "/events/sse":
			agentEvent(w, backend, "1", "run_succeeded", "", obj{"output": "answer", "session_snapshot": obj{"schema_version": 2, "layers": obj{}}})
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
	return requests
}

func verifyDirectTrace(t *testing.T, h *host, agent string, requests <-chan run.AgentRunRequest) {
	b := chatBody()
	b["trace_session_id"] = "external-session"
	events := h.stream(chatPath, b)
	if len(events) < 1 || events[len(events)-1]["event"] != "message_end" || len(requests) != 1 {
		t.Fatal(events)
	}
	req := <-requests
	var tracing obj
	for _, l := range req.Composition.Layers {
		if l.Name == "execution_context" {
			tracing, _ = l.Config["tracing"].(obj)
		}
	}
	if len(tracing) != 8 || tracing["version"] != float64(1) || tracing["sampled"] != true || tracing["capture_content"] != false || tracing["session_id"] != "external-session" {
		t.Fatal(tracing)
	}
	raw, _ := json.Marshal(req)
	visible, _ := json.Marshal(events)
	if strings.Contains(string(raw), "sealed") || strings.Contains(string(visible), "invocation_id") {
		t.Fatal("trace policy leaked")
	}
	var trace, parent, source string
	var outer []byte
	err := h.c.Storage.PG.QueryRow(t.Context(), `SELECT r.trace_id,i.span_id,r.source_id::text,r.outer_trace FROM application_trace_runs r JOIN application_trace_invocations i ON i.run_id=r.id WHERE r.id=$1 AND i.id=$2 AND i.agent_id=$3`, tracing["run_id"], tracing["invocation_id"], agent).Scan(&trace, &parent, &source, &outer)
	var tree domain.TraceTree
	if err != nil || parent != tracing["parent_span_id"] || trace != tracing["trace_id"] || source != req.Key || json.Unmarshal(outer, &tree) != nil || len(tree.Spans) != 1 {
		t.Fatal(err, source, req.Key, string(outer))
	}
	root := tree.Spans[0]
	if root.Attributes["message_execution_state"] != "succeeded" || root.Inputs != nil || root.Outputs != nil {
		t.Fatal(root)
	}
}

func TestNativeAgentTraceWorkflow(t *testing.T) {
	for _, mode := range []string{"workflow_run", "single_step"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			h := newHost(t, nativeDraftGraph)
			h.credentials()
			h.singleAgent(agentSoul, `{"workflow_prompt":"Do it"}`)
			requests := h.traceBackend()
			if mode == "workflow_run" {
				h.exec(`UPDATE workflow_agent_node_bindings SET workflow_id=$1,workflow_version='original'`, h.version)
				h.req.Inputs, h.req.TraceSession = obj{}, "selected"
				turn, err := h.s.Chatflow(ctx, h.req)
				if err != nil {
					t.Fatal(err)
				}
				if h.count("application_trace_runs") != 1 {
					t.Fatal("missing admission snapshot")
				}
				h.exec(`UPDATE apps SET tracing=NULL WHERE id=$1`, h.req.App)
				if result := h.run(turn); result.Status != "succeeded" {
					t.Fatal(result)
				}
			} else {
				p := run.Principal{Tenant: h.c.Tenant, App: h.req.App, User: h.c.Account, Role: "account"}
				raw, err := h.s.Workflows.SingleNode(ctx, workflow.Request{Target: run.Target{Principal: p, Draft: true}, Origin: "debugger", TraceSession: "selected", Inputs: obj{}}, "native")
				if err != nil || strings.Contains(string(raw), "invocation_id") {
					t.Fatal(err, string(raw))
				}
			}
			if len(requests) != 1 {
				t.Fatal("missing request", len(requests))
			}
			wire := agentLayer(<-requests, "execution_context")
			tracing, _ := wire["tracing"].(obj)
			if wire["agent_mode"] != mode || tracing["session_id"] != "selected" || tracing["capture_content"] != false {
				t.Fatal(wire)
			}
			// Upload after the host has persisted its terminal. The invocation
			// subtree must now attach to the actual execution, including previews.
			batch, err := domain.ParseTraceBatch(obj{"run_id": tracing["run_id"], "invocation_id": tracing["invocation_id"], "batch_id": uuid.NewString(), "final": true, "spans": []any{
				obj{"trace_id": tracing["trace_id"], "span_id": "cccccccccccccccc", "parent_span_id": tracing["parent_span_id"], "name": "Generate", "start_time_ns": json.Number("123"), "end_time_ns": json.Number("245"), "status": "ok", "attributes": obj{"gen_ai.operation.name": "chat"}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			q := h.apps.Apps
			if err = q.IngestTrace(ctx, batch, 100, 65536); err != nil {
				t.Fatal(err)
			}
			ref := domain.TraceRunRef{Tenant: h.c.Tenant, App: h.req.App, ID: batch.Run}
			claim := uuid.NewString()
			if ok, err := q.ClaimTrace(ctx, ref, claim, time.Minute, time.Minute); err != nil || !ok {
				t.Fatalf("terminal not captured: %v", err)
			}
			envelope, err := q.ClaimedTrace(ctx, ref, claim)
			if err != nil {
				t.Fatal(err)
			}
			tree, code := envelope.ExportTree()
			if code != "" || len(tree.Spans) < 3 {
				t.Fatal(code, string(envelope.Outer))
			}
			parent := map[string]string{}
			for _, v := range tree.Spans {
				if v.Parent != nil {
					parent[v.ID] = *v.Parent
				}
			}
			anchor := domain.TraceSpanID(wire["node_execution_id"].(string))
			if parent["cccccccccccccccc"] != tracing["parent_span_id"] || parent[parent["cccccccccccccccc"]] != anchor {
				t.Fatal(anchor, parent)
			}
		})
	}
}

func TestAgentCallTrace(t *testing.T) {
	for _, kind := range []string{"dify", "temporary"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			h := newHost(t, greeting)
			h.credentials()
			h.enableAgentTrace()
			h.connectAgent(nil)
			var c parentClient
			var w run.CallWork
			if kind == "dify" {
				c = h.parentClient()
				h.exec("UPDATE agents SET name='Nested researcher' WHERE id=$1", c.target)
				nested := h.callTarget(agentSoul)
				h.exec(`UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE agent_id=$1`, c.target, parentConfig(nested, false))
				w, _ = c.claim("one")
			} else {
				c = h.temporaryClient(agentSoul)
				w = c.claimTemporary()
			}
			h.exec(`UPDATE apps SET tracing=NULL`)
			// Replaying the launch after a policy change must not clear the
			// original binding. A stale permit cannot create an invocation.
			h.apps.BindCallTrace(ctx, c.owner, nil)
			for _, field := range []string{"dispatch", "tenant", "root", "launch", "target"} {
				bad := w
				switch field {
				case "dispatch":
					bad.Token = uuid.NewString()
				case "tenant":
					bad.Parent.Tenant = uuid.NewString()
				case "root":
					bad.Parent.Root = uuid.NewString()
				case "launch":
					bad.Parent.ID = uuid.NewString()
				case "target":
					bad.Record.Target.ID = uuid.NewString()
				}
				if v := h.apps.PrepareChildTrace(ctx, bad); v != nil {
					t.Fatalf("accepted foreign %s", field)
				}
			}
			if h.count("application_trace_invocations") != 1 {
				t.Fatal("invocations before valid dispatch")
			}
			req, err := h.s.Workflows.PrepareCall(ctx, w)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(agentLayer(req, "execution_context")["tracing"])
			var got run.ApplicationTrace
			if err != nil || json.Unmarshal(raw, &got) != nil || got.Session != "parent-session" || !got.Sampled || got.Content {
				t.Fatal(string(raw), err)
			}
			if again := h.apps.PrepareChildTrace(ctx, w); again == nil || *again != got {
				t.Fatal("dispatch replay", again)
			}
			if h.count("application_trace_runs") != 1 || h.count("application_trace_invocations") != 2 {
				t.Fatal("duplicated child")
			}
			var linked bool
			err = h.c.Storage.PG.QueryRow(ctx, `SELECT EXISTS(
    SELECT 1 FROM agent_call_parent_runs p JOIN application_trace_invocations parent ON parent.id=p.trace_invocation_id AND parent.run_id=p.trace_run_id
    JOIN application_trace_invocations child ON child.run_id=parent.run_id AND child.parent_span_id=parent.span_id
    WHERE p.id=$1 AND p.trace_capture_agent AND NOT p.trace_capture_content AND child.id=$2 AND child.span_id=$3
    AND child.agent_id=$4 AND child.agent_call_id=$5)`, c.owner.ID, got.Invocation, got.Parent, w.Record.Target.ID, w.ID).Scan(&linked)
			if err != nil || !linked {
				t.Fatal("unlinked invocation", err)
			}
			if kind == "dify" {
				err = h.c.Storage.PG.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent_call_parent_runs WHERE parent_call_id=$1 AND trace_run_id=$2 AND trace_invocation_id=$3 AND trace_capture_agent AND NOT trace_capture_content)`, w.ID, got.Run, got.Invocation).Scan(&linked)
				if err != nil || !linked {
					t.Fatal("missing grandchild binding", err)
				}
			}
		})
	}
}
