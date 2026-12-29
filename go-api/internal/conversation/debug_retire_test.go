package conversation_test

import (
	"testing"

	"github.com/google/uuid"
)

func TestRetireChatflowDebug(t *testing.T) {
	h := newHost(t, greeting)
	h.draft(greeting)
	ctx := t.Context()
	req := h.req
	req.Role, req.User, req.Session, req.Origin = "account", h.c.Account, h.c.Account, "debugger"
	attach := func(id string) {
		t.Helper()
		workspace := uuid.NewString()
		h.exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
            VALUES($1,$2,$3,'conversation',$4,'agent:session',$5)`, workspace, req.Tenant, req.App, id, "workspace-"+workspace)
		h.exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
            VALUES($1,$2,$3,$4,$5,$6,'snapshot',$7)`, uuid.NewString(), req.Tenant, req.App, workspace, uuid.NewString(), uuid.NewString(), "binding-"+workspace)
	}
	seed := func(account, origin string, deleted bool) {
		t.Helper()
		id := uuid.NewString()
		h.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_account_id,invoke_from,is_deleted)
            VALUES($1,$2,'advanced-chat','test','{}','normal','console',$3,$4,$5)`, id, req.App, account, origin, deleted)
		attach(id)
	}
	seed(uuid.NewString(), "debugger", false)
	seed(req.User, "explore", false)
	seed(req.User, "debugger", true)
	seed(req.User, "debugger", false)
	check := func(active, retired int) {
		t.Helper()
		if h.count("agent_workspaces WHERE status='active' AND active_guard=1") != active || h.count("agent_workspace_bindings WHERE status='active'") != active || h.count("agent_workspaces WHERE status='retired' AND active_guard IS NULL AND retired_at IS NOT NULL") != retired || h.count("agent_workspace_bindings WHERE status='retired' AND retired_at IS NOT NULL") != retired {
			t.Fatalf("expected %d active, %d retired", active, retired)
		}
	}
	h.exec("ALTER TABLE go_workflow_jobs ADD CONSTRAINT reject_job CHECK(false)")
	if _, err := h.s.Chatflow(ctx, req); err == nil {
		t.Fatal("expected rejection")
	}
	check(4, 0)
	h.exec("ALTER TABLE go_workflow_jobs DROP CONSTRAINT reject_job")
	turn, err := h.s.Chatflow(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	check(3, 1)
	h.run(turn)
	attach(turn.Conversation)
	seed(req.User, "debugger", false)
	req.Conversation = turn.Conversation
	if _, err = h.s.Chatflow(ctx, req); err != nil {
		t.Fatal(err)
	}
	check(5, 1)
	path := "/console/api/apps/" + req.App + "/advanced-chat/workflows/draft/conversations/workspaces/retire"
	for range 2 {
		if raw := h.c.Do("POST", path, "application/json", nil, 204); len(raw) != 0 {
			t.Fatal(string(raw))
		}
		check(3, 3)
	}
	if h.count("conversations") != 6 || h.count("messages") != 2 {
		t.Fatal("debug history was removed")
	}
	h.exec("UPDATE apps SET mode='workflow' WHERE id=$1", req.App)
	h.c.Do("POST", path, "application/json", nil, 404)
}
