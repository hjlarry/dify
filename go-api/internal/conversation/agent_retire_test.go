package conversation_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestAgentConversationRetirement(t *testing.T) {
	ctx := t.Context()
	h := newHost(t, greeting)
	h.credentials()
	h.connectAgent(nil)
	wf := h.s.Workflows
	wf.AgentShellEnabled = true
	root := h.parentClient()
	h.exec("UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE agent_id=$1", root.target, `{"allow_temporary_agents":true,`+agentSoul[1:])
	first, _, auth := root.prepareChild(false)
	root.bindChild(first, auth)
	native := auth["run_id"].(string)
	launch, err := wf.Runs.NestedLaunch(ctx, first.CallPermit, native)
	if err != nil || launch == nil {
		t.Fatal(err)
	}
	capability, err := run.CallCapability(wf.Providers.Auth.Config.SecretKey, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	next := parentClient{host: h, owner: launch.Parent, capability: capability, native: native, target: uuid.NewString()}
	second, _, child := next.prepareChild(true)
	next.bindChild(second, child)
	if h.count("agent_workspaces WHERE status='active'") != 3 || h.count("agent_workspace_bindings WHERE status='active'") != 3 {
		t.Fatal("expected three workspaces")
	}
	var binding string
	if err = h.c.Storage.PG.QueryRow(ctx, "SELECT agent_workspace_binding_id::text FROM conversations WHERE id=$1", root.owner.Conversation).Scan(&binding); err != nil {
		t.Fatal(err)
	}
	// A failed root check must roll back descendant stops and retirements.
	h.exec("UPDATE conversations SET agent_workspace_binding_id=$1 WHERE id=$2", uuid.NewString(), root.owner.Conversation)
	if err = h.s.DeleteConversation(ctx, h.req.Caller, root.owner.Conversation); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	if h.count("go_conversation_deletions") != 0 || h.count("agent_workspaces WHERE status='active'") != 3 || h.count("agent_calls WHERE stop_requested_at IS NOT NULL") != 0 || h.count("agent_call_parent_runs WHERE closed_at IS NULL") != 2 {
		t.Fatal("partial retirement")
	}
	h.exec("UPDATE conversations SET agent_workspace_binding_id=$1 WHERE id=$2", binding, root.owner.Conversation)
	h.exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref) VALUES($1,$2,$3,'conversation',$4,'other','other')`, uuid.NewString(), h.c.Tenant, root.owner.App, uuid.NewString())
	if err = h.s.DeleteConversation(ctx, h.req.Caller, root.owner.Conversation); err != nil {
		t.Fatal(err)
	}
	if h.count("go_conversation_deletions") != 1 || h.count("agent_workspaces WHERE status='retired' AND active_guard IS NULL") != 3 || h.count("agent_workspace_bindings WHERE status='retired'") != 3 || h.count("agent_workspaces WHERE status='active'") != 1 {
		t.Fatal("wrong retirement scope")
	}
	if h.count("agent_calls WHERE stop_requested_at IS NOT NULL") != 2 || h.count("agent_call_parent_runs WHERE closed_at IS NULL") != 0 {
		t.Fatal("missed cancellation")
	}
	if _, err = wf.Runs.RegisterCallParent(ctx, root.owner, time.Minute); !errors.Is(err, run.ErrCallInactive) {
		t.Fatal("deleted message registered again", err)
	}
	if err = h.s.DeleteConversation(ctx, h.req.Caller, root.owner.Conversation); !errors.Is(err, domain.ErrConversation) {
		t.Fatal(err)
	}
}
