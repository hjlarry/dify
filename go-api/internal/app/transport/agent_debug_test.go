package transport_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentDebugThreads(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	item := f.call("POST", "/agent", `{"name":"Preview"}`, 201)
	agent, app := item["id"].(string), item["app_id"].(string)
	sc := domain.Scope{Tenant: f.tenant, Account: f.account, Agent: agent}
	byApp := domain.Scope{Tenant: f.tenant, Account: f.account, App: app}
	open := func(owner domain.Scope, build bool, conversation string) domain.AgentDebug {
		t.Helper()
		v, err := f.store.PrepareAgentDebug(ctx, owner, build, conversation)
		if err != nil || v.App != app || v.Agent != agent || v.Conversation == "" || v.ID == "" {
			t.Fatal(v, err)
		}
		return v
	}
	if _, err := f.store.PrepareAgentDebug(ctx, sc, true, ""); err == nil {
		t.Fatal("missing Build draft fell back to shared draft")
	}
	checkout := f.call("POST", "/agent/"+agent+"/build-draft/checkout", "{}", 200)
	personal := open(sc, true, "")
	if personal.Kind != "build_draft" || personal.ID != checkout["draft"].(map[string]any)["id"] || open(byApp, true, personal.Conversation) != personal {
		t.Fatal(personal)
	}
	preview := open(byApp, false, "")
	if preview.Kind != "draft" || preview.ID == personal.ID || preview.Conversation == personal.Conversation || open(sc, false, preview.Conversation) != preview {
		t.Fatal(preview)
	}
	other := sc
	other.Account = uuid.NewString()
	if _, err := f.store.PrepareAgentDebug(ctx, other, true, personal.Conversation); err == nil {
		t.Fatal("private Build draft")
	}
	if _, err := f.store.PrepareAgentDebug(ctx, other, false, preview.Conversation); !errors.Is(err, domain.ErrDebugConversation) {
		t.Fatal(err)
	}
	teammate := open(other, false, "")
	if teammate.ID != preview.ID || teammate.Conversation == preview.Conversation {
		t.Fatal(teammate)
	}
	workspace, binding := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
 VALUES($1,$2,$3,'conversation',$4,'root','preview-work')`, workspace, f.tenant, app, preview.Conversation)
	pgtest.Exec(t, f.db, `INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
 VALUES($1,$2,$3,$4,$5,$6,'draft','run')`, binding, f.tenant, app, workspace, agent, preview.ID)
	pgtest.Exec(t, f.db, "UPDATE conversations SET agent_workspace_binding_id=$1 WHERE id=$2", binding, preview.Conversation)
	next := open(sc, false, "")
	if next == preview || open(other, false, teammate.Conversation) != teammate || open(sc, true, "") != personal {
		t.Fatal(next)
	}
	if _, err := f.store.PrepareAgentDebug(ctx, sc, false, preview.Conversation); !errors.Is(err, domain.ErrDebugConversation) {
		t.Fatal(err)
	}
	var retired bool
	if err := f.db.QueryRow(ctx, `SELECT w.status='retired' AND b.status='retired' AND c.agent_workspace_binding_id IS NULL FROM agent_workspaces w
 JOIN agent_workspace_bindings b ON b.workspace_id=w.id JOIN conversations c ON c.id=w.owner_id WHERE b.id=$1`, binding).Scan(&retired); err != nil || !retired {
		t.Fatal(retired, err)
	}
	pgtest.Exec(t, f.db, "UPDATE conversations SET is_deleted=true WHERE id=$1", personal.Conversation)
	var wg sync.WaitGroup
	results := make(chan string, 6)
	for range cap(results) {
		wg.Go(func() {
			v, err := f.store.PrepareAgentDebug(ctx, sc, true, "")
			if err != nil {
				t.Error(err)
			}
			results <- v.Conversation
		})
	}
	wg.Wait()
	close(results)
	fresh := open(sc, true, "")
	for id := range results {
		if id == personal.Conversation || id != fresh.Conversation {
			t.Fatal(id, fresh)
		}
	}
}
