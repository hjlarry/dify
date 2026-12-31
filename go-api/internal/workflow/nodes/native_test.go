package nodes_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type nativeFixture struct {
	skills           domain.WorkspaceSkills
	job              string
	launches, closed []string
	acknowledged     []engine.Fields
	requests         []domain.AgentRunRequest
	states           []engine.Fields
	consume          func(context.Context, string, string, func(domain.AgentEvent) error) error
	cancelled        string
	failSave         bool
}

func (f *nativeFixture) Open(_ context.Context, scope domain.AgentScope) (domain.AgentSession, error) {
	return domain.AgentSession{Scope: scope, Binding: "binding", Agent: "pinned", Participant: "participant", SnapshotID: "release", Job: f.job, Config: strings.Replace(nativeSoul, "{", `{"call_agents":[{"kind":"dify","agent_id":"target"}],`, 1), BackendRef: "workspace-secret"}, nil
}
func (f *nativeFixture) Save(ctx context.Context, s domain.AgentSession, state engine.Fields) (domain.AgentSession, error) {
	if ctx.Err() != nil {
		return s, ctx.Err()
	}
	if f.failSave {
		return s, domain.ErrAgentConflict
	}
	f.states = append(f.states, state)
	s.Snapshot = state
	return s, nil
}
func (f *nativeFixture) Create(_ context.Context, r domain.AgentRunRequest) (domain.AgentRun, error) {
	f.requests = append(f.requests, r)
	return domain.AgentRun{ID: fmt.Sprint("backend-", len(f.requests)), Status: "running"}, nil
}
func (f *nativeFixture) Events(ctx context.Context, id, cursor string, emit func(domain.AgentEvent) error) error {
	return f.consume(ctx, id, cursor, emit)
}
func (f *nativeFixture) Cancel(ctx context.Context, id, reason string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	f.cancelled = id + " " + reason
	return nil
}
func (f *nativeFixture) run(t *testing.T, ctx context.Context, config string) (engine.Result, []engine.Chunk, error) {
	t.Helper()
	_, rt, _ := nativeInput(t, false)
	runtime := nodes.NativeRuntime{Skills: f.skills, Calls: f, Owner: agentOwner(), Models: rt, Backend: f, Sessions: f, InvokeFrom: "debugger"}
	if f.skills != nil {
		runtime.Resources = func(_ context.Context, _ engine.Invocation, session domain.AgentSession, soul domain.AgentSoul) (nodes.NativeResources, error) {
			var res nodes.NativeResources
			res.Config, res.Warnings = nodes.NativeConfig(soul, session)
			shell, err := nodes.NativeShell(soul, "")
			res.Shell = shell
			return res, err
		}
	}
	exec := nodes.NativeAgent(runtime)
	in := engine.Invocation{ID: "exec", RunID: "run", Node: agentNode(t, `"version":"2","agent_node_kind":"dify_agent","agent_task":"untrusted","agent_session_generation":"graph"`+config), Variables: engine.NewPool()}
	var chunks []engine.Chunk
	out, err := exec(ctx, in, func(c engine.Chunk) error { chunks = append(chunks, c); return nil })
	return out, chunks, err
}
func agentState(run string) engine.Fields {
	return engine.Fields{"schema_version": 2, "layers": engine.Fields{"history": engine.Fields{"content": "private-" + run}}}
}

func TestNativeAgentOutputRetry(t *testing.T) {
	f := nativeFixture{job: `{"workflow_prompt":"trusted task","declared_outputs":[{"name":"answer","type":"number","failure_strategy":{"retry":{"enabled":true,"max_retries":1}}}],"output_routes":{"enabled":true,"routes":[{"id":"yes","name":"positive"},{"id":"no","name":"negative"}]}}`}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("search")))
	limits := domain.AgentToolLimits{digest: {Identity: "search", Limit: 2, Used: 1, Calls: map[string]int{"call": 1}}}
	f.consume = func(_ context.Context, run, after string, yield func(domain.AgentEvent) error) error {
		if after != "" {
			t.Error(after)
		}
		if err := yield(domain.AgentEvent{ID: "1-0", Run: run, Type: "pydantic_ai_event", Delta: "do not stream", Data: engine.Fields{"event_kind": "function_tool_call", "part": engine.Fields{"tool_call_id": "call", "part_kind": "tool-call", "tool_name": "search"}}}); err != nil {
			return err
		}
		var answer any = "do not expose"
		if run == "backend-2" {
			answer = 42
		}
		return yield(domain.AgentEvent{ID: "2-0", Run: run, Type: "run_succeeded", Data: engine.Fields{"output": engine.Fields{"switch": "yes", "answer": answer}, "session_snapshot": agentState(run), "usage": engine.Fields{"prompt_tokens": 3, "completion_tokens": 2}}, ToolLimits: limits})
	}
	out, chunks, err := f.run(t, t.Context(), `,"agent_output_routes":{"enabled":true}`)
	if err != nil || len(chunks) != 0 || len(f.requests) != 2 || len(f.states) != 2 || out.Handle != "yes" || out.Outputs["answer"] != 42 || out.Usage.Total != 10 {
		t.Fatal(err, chunks, out)
	}
	if strings.Join(f.launches, ",") != "attempt-0,attempt-1" || strings.Join(f.closed, ",") != "backend-1,backend-2" || len(f.acknowledged) != 2 {
		t.Fatal("attempt isolation failed")
	}
	a, b := f.requests[0], f.requests[1]
	raw, _ := json.Marshal(b)
	if a.Key != "run:exec" || b.Key != "run:exec:retry-1" || a.Snapshot != nil || b.Snapshot == nil || len(a.ToolLimits) > 0 || b.ToolLimits[digest].Used != 1 || !strings.Contains(string(raw), "expected number, got str") || !strings.Contains(string(raw), "trusted task") || strings.Contains(string(raw), "untrusted") {
		t.Fatal(a, b)
	}
	log := out.Metadata["agent_log"].(engine.Fields)
	if log["attempt"] != 1 || len(log["action_logs"].([]engine.Fields)) != 2 || out.Process["agent_id"] != "pinned" || out.Process["agent_session_generation"] != "graph" {
		t.Fatal(out)
	}
	data, _ := json.Marshal([]any{out.Inputs, out.Metadata})
	for _, secret := range []string{"private-capability", "workspace-secret", "private-backend", "fixture-private", "do not expose"} {
		if strings.Contains(string(data), secret) {
			t.Error("leaked private material")
		}
	}
}

func TestNativeAgentStreamLifecycle(t *testing.T) {
	for _, mode := range []string{"success", "save-conflict", "backend-error", "disconnect", "cancel", "bad-event"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := nativeFixture{job: `{}`, failSave: mode == "save-conflict"}
			f.consume = func(c context.Context, run, after string, yield func(domain.AgentEvent) error) error {
				if after != "" {
					if after != "2-0" || c.Err() != nil || f.cancelled == "" {
						t.Fatal("wrong cancellation cursor", after, c.Err())
					}
					return yield(domain.AgentEvent{Run: run, Type: "run_cancelled", Data: engine.Fields{"session_snapshot": agentState(run)}})
				}
				for i, s := range []string{"你", "好"} {
					if err := yield(domain.AgentEvent{ID: fmt.Sprint(i+1, "-0"), Type: "pydantic_ai_event", Run: run, Delta: s}); err != nil {
						return err
					}
				}
				switch mode {
				case "disconnect":
					return domain.ErrAgentInterrupted
				case "cancel":
					cancel()
					return c.Err()
				case "backend-error":
					return yield(domain.AgentEvent{Run: run, Type: "run_failed", Data: engine.Fields{"error": "backend failure", "error_type": "custom", "session_snapshot": agentState(run), "usage": engine.Fields{"total_tokens": 7}}})
				case "bad-event":
					return yield(domain.AgentEvent{Run: "foreign", Type: "run_cancelled"})
				}
				return yield(domain.AgentEvent{Run: run, Type: "run_succeeded", Data: engine.Fields{"output": "你好", "session_snapshot": agentState(run)}})
			}
			out, chunks, err := f.run(t, ctx, "")
			if len(chunks) < 2 || chunks[0].Text != "你" || chunks[1].Text != "好" || len(f.requests) != 1 {
				t.Fatal(chunks, f.requests)
			}
			if len(f.closed) != 1 || f.closed[0] != "backend-1" || len(f.acknowledged) != len(f.states) {
				t.Fatal("receipt differed from saved snapshots", f.closed, len(f.acknowledged), len(f.states))
			}
			var nodeErr *engine.NodeError
			switch mode {
			case "success", "save-conflict":
				detail := out.Metadata["agent_log"].(engine.Fields)["agent_backend"].(engine.Fields)
				if err != nil || out.Outputs["text"] != "你好" || len(chunks) != 3 || !chunks[2].Final || detail["agent_message_delta_length"] != 2 || detail["session_snapshot_persisted"] == f.failSave || f.cancelled != "" {
					t.Fatal(out, err)
				}
			case "backend-error":
				if !errors.As(err, &nodeErr) || nodeErr.Type != "custom" || f.cancelled != "" || out.Usage.Total != 7 || len(f.states) != 1 {
					t.Fatal(out, err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) || f.cancelled != "backend-1 workflow_graph_aborted" || len(f.states) != 1 {
					t.Fatal(f, err)
				}
			case "disconnect":
				if !errors.As(err, &nodeErr) || nodeErr.Type != "agent_backend_stream_error" || len(f.states) != 1 || f.cancelled != "backend-1 stream_ended_without_terminal_event" {
					t.Fatal(err, f)
				}
			case "bad-event":
				if err == nil || len(f.states) != 0 || f.cancelled != "backend-1 event_stream_failed" {
					t.Fatal(err, f)
				}
			}
		})
	}
}

func (f *nativeFixture) LaunchCalls(_ context.Context, r nodes.NativeRequest, _ *domain.TemporaryPlan, _ []engine.File) (*domain.CallLaunch, domain.AgentLayer, map[string]string, error) {
	id := fmt.Sprintf("attempt-%d", r.Attempt)
	f.launches = append(f.launches, id)
	layer, names := domain.CallLayer("private-capability", false, nil)
	return &domain.CallLaunch{Parent: domain.CallParent{ID: id}}, layer, names, nil
}
func (f *nativeFixture) BindCalls(_ context.Context, l *domain.CallLaunch, id string) error {
	l.Native = id
	return nil
}
func (f *nativeFixture) CloseCalls(_ context.Context, l *domain.CallLaunch, saved engine.Fields) {
	f.closed = append(f.closed, l.Native)
	if saved != nil {
		f.acknowledged = append(f.acknowledged, saved)
	}
}

type sessionSkills func(context.Context, domain.SkillSelection) ([]domain.AgentAsset, error)

func (f sessionSkills) RuntimeSkills(ctx context.Context, sel domain.SkillSelection) ([]domain.AgentAsset, error) {
	return f(ctx, sel)
}

// spec: agent-v2-skills/use-an-earlier-snapshot-after-publishing-different-bindings
func TestNativeAgentWorkspaceSkills(t *testing.T) {
	f := nativeFixture{job: `{"workflow_prompt":"trusted task"}`}
	lookups := 0
	f.skills = sessionSkills(func(_ context.Context, sel domain.SkillSelection) ([]domain.AgentAsset, error) {
		lookups++
		if sel != (domain.SkillSelection{Tenant: agentOwner().Tenant, Agent: "pinned", Snapshot: "release"}) {
			t.Fatalf("skill selection %#v", sel)
		}
		return []domain.AgentAsset{{WorkspaceSkillID: "private-binding-id", ID: "private-archive-id", Name: "book-flight", Description: "Reserve a flight"}}, nil
	})
	f.consume = func(_ context.Context, run, after string, yield func(domain.AgentEvent) error) error {
		return yield(domain.AgentEvent{Run: run, Type: "run_succeeded", Data: engine.Fields{"output": "ok", "session_snapshot": agentState(run)}})
	}
	_, _, err := f.run(t, t.Context(), "")
	if err != nil || lookups != 1 || len(f.requests) != 1 {
		t.Fatal(err, lookups, len(f.requests))
	}
	raw, err := json.Marshal(f.requests[0])
	if err != nil || !strings.Contains(string(raw), "Reserve a flight") || !strings.Contains(string(raw), "book-flight") || strings.Contains(string(raw), "private-binding-id") || strings.Contains(string(raw), "private-archive-id") {
		t.Fatalf("skill metadata %s %v", raw, err)
	}
	f.skills = sessionSkills(func(context.Context, domain.SkillSelection) ([]domain.AgentAsset, error) {
		return nil, errors.New("store offline")
	})
	if _, _, err = f.run(t, t.Context(), ""); err == nil || len(f.requests) != 1 {
		t.Fatal("dispatched despite skill failure", err)
	}
}
