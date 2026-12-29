package conversation_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (h *host) debugAgent(build bool, config string) (string, domain.AgentVersion) {
	h.t.Helper()
	agent, _ := h.nativeApp(`{"name":"published"}`)
	h.req.Role, h.req.User, h.req.Origin = "account", h.c.Account, "debugger"
	conversation := uuid.NewString()
	v := domain.AgentVersion{Agent: agent, Snapshot: uuid.NewString(), DraftKind: "draft", Config: config}
	draft, account := "draft", ""
	if build {
		v.DraftKind, draft, account = "build_draft", "debug_build", h.c.Account
	}
	h.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_account_id,invoke_from)
 VALUES($1,$2,'agent','test','{}','normal','console',$3,'debugger')`, conversation, h.req.App, h.c.Account)
	h.exec(`INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,account_id,draft_owner_key,config_snapshot,created_by,updated_by)
 VALUES($1,$2,$3,$4,nullif($5::text,'')::uuid,$5::text,$6,$7,$7)`, v.Snapshot, h.c.Tenant, agent, draft, account, config, h.c.Account)
	h.exec(`INSERT INTO agent_debug_conversations(tenant_id,agent_id,app_id,account_id,draft_type,conversation_id)
 VALUES($1,$2,$3,$4,$5,$6)`, h.c.Tenant, agent, h.req.App, h.c.Account, draft, conversation)
	return conversation, v
}

type rotatedAllocator struct {
	allocating
	onAllocate func()
}

func (a *rotatedAllocator) Allocate(ctx context.Context, r run.AllocateAgentBinding) (run.AgentAllocation, error) {
	a.onAllocate()
	return a.allocating.Allocate(ctx, r)
}

func TestAgentDebugSessions(t *testing.T) {
	for _, kind := range []string{"draft", "build_draft"} {
		t.Run(kind, func(t *testing.T) {
			h := newHost(t, greeting)
			ctx := t.Context()
			conversation, v := h.debugAgent(kind == "build_draft", `{"name":"draft"}`)
			turn := h.agentTurn(conversation)
			if err := h.s.Store.AdmitDirect(ctx, &turn, 2); err != nil {
				t.Fatal(err)
			}
			scope := v.Scope(turn)
			allocator := &allocating{}
			svc := h.s.Workflows.AgentSessions(allocator)
			wrong := scope
			wrong.DraftKind = ""
			if _, err := svc.Open(ctx, wrong); !errors.Is(err, run.ErrAgentBinding) {
				t.Fatal(err)
			}
			wrong = scope
			wrong.Owner.User = uuid.NewString()
			if _, err := svc.Open(ctx, wrong); !errors.Is(err, run.ErrAgentBinding) {
				t.Fatal(err)
			}
			if allocator.count.Load() != 0 {
				t.Fatal("allocated for invalid caller")
			}
			opened, err := svc.Open(ctx, scope)
			if err != nil || opened.Config != v.Config || opened.SnapshotID != v.Snapshot {
				t.Fatal(opened, err)
			}
			var valid bool
			if err = h.c.Storage.PG.QueryRow(ctx, `SELECT b.agent_config_version_kind=$1 AND w.owner_scope_key='root'
 AND CASE WHEN $1='draft' THEN c.agent_workspace_binding_id=b.id AND d.agent_workspace_binding_id IS NULL AND w.owner_type='conversation' AND w.owner_id=c.id
 ELSE d.agent_workspace_binding_id=b.id AND c.agent_workspace_binding_id IS NULL AND w.owner_type='build_draft' AND w.owner_id=d.id END
 FROM agent_workspace_bindings b JOIN agent_workspaces w ON w.id=b.workspace_id JOIN agent_config_drafts d ON d.id=b.agent_config_version_id
 JOIN conversations c ON c.id=$2 WHERE b.id=$3`, kind, conversation, opened.Participant).Scan(&valid); err != nil || !valid {
				t.Fatal(valid, err)
			}
			saved, err := svc.Save(ctx, opened, obj{"seq": json.Number("1")})
			if err != nil {
				t.Fatal(err)
			}
			resumed, err := svc.Open(ctx, scope)
			if err != nil || resumed.Participant != opened.Participant || resumed.Previous != saved.Previous || allocator.count.Load() != 1 {
				t.Fatal(resumed, err)
			}
			h.exec(`UPDATE agent_debug_conversations SET conversation_id=gen_random_uuid() WHERE agent_id=$1`, v.Agent)
			if _, err = svc.Save(ctx, resumed, obj{"seq": 2}); !errors.Is(err, run.ErrAgentConflict) {
				t.Fatal(err)
			}
			if _, err = svc.Open(ctx, scope); !errors.Is(err, run.ErrAgentBinding) {
				t.Fatal(err)
			}
		})
	}
}

func TestAgentDebugAllocationRace(t *testing.T) {
	h := newHost(t, greeting)
	conversation, v := h.debugAgent(true, `{"name":"v1"}`)
	turn := h.agentTurn(conversation)
	if err := h.s.Store.AdmitDirect(t.Context(), &turn, 2); err != nil {
		t.Fatal(err)
	}
	allocator := &rotatedAllocator{onAllocate: func() {
		h.exec(`UPDATE agent_config_drafts SET config_snapshot='{"name":"v2"}' WHERE id=$1`, v.Snapshot)
	}}
	_, err := h.s.Workflows.AgentSessions(allocator).Open(t.Context(), v.Scope(turn))
	if !errors.Is(err, run.ErrAgentConflict) || allocator.destroyed.Load() != 1 {
		t.Fatal(err, allocator.destroyed.Load())
	}
}

func (h *host) debugCallback(build bool, config string) (domain.Turn, domain.AgentCaller) {
	h.t.Helper()
	conversation, v := h.debugAgent(build, config)
	turn := h.agentTurn(conversation)
	ctx := h.t.Context()
	if err := h.s.Store.AdmitDirect(ctx, &turn, 2); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.s.Workflows.AgentSessions(&allocating{}).Open(ctx, v.Scope(turn)); err != nil {
		h.t.Fatal(err)
	}
	return turn, domain.AgentCaller{App: turn.App, Tenant: turn.Tenant, Role: turn.Role, User: turn.User, Origin: turn.Origin, Conversation: turn.Conversation, Agent: v.Agent, Snapshot: v.Snapshot, Kind: v.DraftKind}
}

func TestAgentDebugCallbacks(t *testing.T) {
	for _, kind := range []string{"draft", "build_draft"} {
		t.Run(kind, func(t *testing.T) {
			h := toolHost(t, lookupMedia)
			turn, caller := h.debugCallback(kind == "build_draft", nativeTools("builtin"))
			invoke := func(c domain.AgentCaller, status int) {
				t.Helper()
				h.inner(modelPath, "test-inner", agentModelRequest(c), status)
			}
			invoke(caller, 200)
			wrong := caller
			wrong.Snapshot = uuid.NewString()
			invoke(wrong, 403)
			wrong = caller
			wrong.User = uuid.NewString()
			invoke(wrong, 403)
			wrong = caller
			wrong.Kind = "snapshot"
			invoke(wrong, 403)
			wrong = caller
			if kind == "draft" {
				wrong.Kind = "build_draft"
			} else {
				wrong.Kind = "draft"
			}
			invoke(wrong, 403)
			tool := obj{"provider_type": "builtin", "provider_id": "demo", "tool_name": "lookup", "runtime_parameters": obj{"fixed": "server"}, "tool_parameters": obj{"query": "ok"}}
			h.inner(agentToolPath, "test-inner", obj{"caller": caller, "tool": tool}, 200)
			if err := h.s.StopTask(t.Context(), turn.Caller, turn.Task); err != nil {
				t.Fatal(err)
			}
			invoke(caller, 403)
		})
	}
}

func TestAgentDebugSpaces(t *testing.T) {
	h := newHost(t, greeting)
	turn, c := h.debugCallback(true, nativeSpace(controlSpace))
	issued := h.spaceGateway("https://example.org/api")
	payload := spaceBody(c)
	payload["command"] = obj{"command_id": uuid.NewString(), "command": "spaces"}
	h.inner(prepareSpacePath, "test-inner", payload, 200)
	if len(issued) != 1 {
		t.Fatal("grant count", len(issued))
	}
	ctx := t.Context()
	if err := h.s.StopTask(ctx, turn.Caller, turn.Task); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.Store.AgentSpaceOwner(ctx, c); err != nil {
		t.Fatal("late report", err)
	}
	h.exec("UPDATE agent_debug_conversations SET conversation_id=gen_random_uuid() WHERE agent_id=$1", c.Agent)
	if _, err := h.s.Store.AgentSpaceOwner(ctx, c); err == nil {
		t.Fatal("stale report")
	}
}
