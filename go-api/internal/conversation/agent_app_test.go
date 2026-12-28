package conversation_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (h *host) nativeApp(config string) (string, string) {
	h.t.Helper()
	h.req.Mode = "agent"
	h.exec("UPDATE apps SET mode='agent',workflow_id=NULL WHERE id=$1", h.req.App)
	id, version := uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO agents(id,tenant_id,app_id,name,description,scope,source,active_config_snapshot_id) VALUES ($1,$2,$3,'Agent','','roster','agent_app',$4)`, id, h.c.Tenant, h.req.App, version)
	h.exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES ($1,$2,$3,1,$4)`, version, h.c.Tenant, id, config)
	return id, version
}

func (h *host) publishAgent(id, version string, n int) {
	h.t.Helper()
	h.exec(`INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation) VALUES($1,$2,$3,$4,$5,'publish_draft')`, uuid.NewString(), h.c.Tenant, id, version, n)
	h.exec("UPDATE agents SET active_config_snapshot_id=$2 WHERE id=$1", id, version)
}

func (h *host) agentTurn(conversation string) domain.Turn {
	h.t.Helper()
	ctx := h.t.Context()
	req := h.req
	req.Conversation = conversation
	turn, _, err := h.s.Store.Prepare(ctx, req)
	if err != nil {
		h.t.Fatal(err)
	}
	turn.Inputs = json.RawMessage("{}")
	return turn
}

func TestPublishedAgentGeneration(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	id, version := h.nativeApp(`{"name":"v1"}`)
	turn := h.agentTurn("")
	if _, err := h.s.Store.AgentVersion(ctx, turn); !errors.Is(err, domain.ErrAgentNotPublished) {
		t.Fatal(err)
	}
	h.publishAgent(id, version, 1)
	got, err := h.s.Store.AgentVersion(ctx, turn)
	if err != nil || got.Agent != id || got.Snapshot != version || got.Config != `{"name":"v1"}` {
		t.Fatal(got, err)
	}
	if err := h.s.Store.AdmitDirect(ctx, &turn, 2); err != nil {
		t.Fatal(err)
	}
	workspace, binding, next := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref) VALUES($1,$2,$3,'conversation',$4,'root','private-w')`, workspace, h.c.Tenant, h.req.App, turn.Conversation)
	h.exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref) VALUES($1,$2,$3,$4,$5,$6,'snapshot','private-b')`, binding, h.c.Tenant, h.req.App, workspace, id, version)
	h.exec("UPDATE conversations SET agent_workspace_binding_id=$1 WHERE id=$2", binding, turn.Conversation)
	h.exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES ($1,$2,$3,2,'{}')`, next, h.c.Tenant, id)
	h.publishAgent(id, next, 2)
	old := h.agentTurn(turn.Conversation)
	if v, err := h.s.Store.AgentVersion(ctx, old); err != nil || v != got {
		t.Fatal(v, err)
	}
	if v, err := h.s.Store.AgentVersion(ctx, h.agentTurn("")); err != nil || v.Snapshot != next {
		t.Fatal(v, err)
	}
	h.exec("UPDATE agent_workspaces SET owner_id=$2 WHERE id=$1", workspace, uuid.NewString())
	if _, err := h.s.Store.AgentVersion(ctx, old); !errors.Is(err, run.ErrAgentBinding) {
		t.Fatal(err)
	}
	old.User = uuid.NewString()
	if _, err := h.s.Store.AgentVersion(ctx, old); !errors.Is(err, domain.ErrConversation) {
		t.Fatal(err)
	}
}
