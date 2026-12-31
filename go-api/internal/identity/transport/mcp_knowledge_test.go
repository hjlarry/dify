package transport_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (f *openFixture) mcpSpace(owner, visibility string, blocked bool) string {
	f.t.Helper()
	id := uuid.NewString()
	pgtest.Exec(f.t, f.db, `insert into knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state,visibility)
 values($1,$2,$3,$4,gen_random_uuid(),'active',$5)`, id, f.tenant, owner, uuid.NewString(), visibility)
	if blocked {
		pgtest.Exec(f.t, f.db, `insert into knowledge_fs_external_access_policies(tenant_id,control_space_id,personal_agent_enabled) values($1,$2,false)`, f.tenant, id)
	}
	return id
}

type knowledgeMCPPermissions struct {
	commercial.CommunityPorts
	f      *openFixture
	deny   string
	fail   bool
	seen   []string
	onRead func()
}

func (p *knowledgeMCPPermissions) KnowledgeSpaceBatch(_ context.Context, tenant, account string, ids []string, query bool) (map[string]bool, error) {
	if query || tenant != p.f.tenant || account != p.f.owner {
		p.f.t.Fatal("incorrect permission context")
	}
	if p.fail {
		return nil, errors.New("unavailable")
	}
	p.seen = slices.Clone(ids)
	if p.onRead != nil {
		p.onRead()
	}
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = id != p.deny
	}
	return out, nil
}

// spec: knowledge-agent-access/blocked-knowledge-base-in-the-picker
// spec: knowledge-agent-access/a-chosen-knowledge-base-became-unavailable
// spec: knowledge-agent-access/more-than-100-knowledge-bases
// spec: knowledge-agent-access/a-chosen-knowledge-base-has-personal-agents-turned-off
// spec: knowledge-agent-access/new-connection-while-the-workspace-switch-is-off
func TestMCPKnowledgeChecks(t *testing.T) {
	f := openTest(t)
	ctx := t.Context()
	account, tenant := f.owner, f.tenant
	other := uuid.NewString()
	pgtest.Exec(t, f.db, `insert into accounts(id,name,email,status) values ($1,'Other','other@example.org','active')`, other)
	mine := f.mcpSpace(account, "only_me", false)
	blocked := f.mcpSpace(account, "only_me", true)
	private := f.mcpSpace(other, "only_me", true)
	partial := f.mcpSpace(other, "partial_members", true)
	shared := f.mcpSpace(other, "all_team_members", false)
	pending := f.mcpSpace(account, "only_me", true)
	pgtest.Exec(t, f.db, `update knowledge_fs_control_spaces set state='provisioning',knowledge_space_id=null where id=$1`, pending)
	pgtest.Exec(t, f.db, `insert into knowledge_fs_control_space_permissions(tenant_id,control_space_id,account_id,role) values($1,$2,$3,'viewer')`, tenant, partial, account)
	view := func(enabled bool, ids ...string) {
		t.Helper()
		slices.Sort(ids)
		field, err := f.auth.DescribeMCPKnowledge(ctx, tenant, account)
		if err != nil || field.Enabled != enabled || field.Blocked == nil || !slices.Equal(field.Blocked, ids) {
			t.Fatal(field, ids, err)
		}
	}
	check := func(ids []string, code string, denied ...string) {
		t.Helper()
		_, err := f.auth.CheckMCPKnowledge(ctx, tenant, account, ids)
		var detailed *domain.MCPConsentError
		if len(denied) != 0 {
			if !errors.As(err, &detailed) || detailed.Code != code || !slices.Equal(detailed.Details["knowledge_base_ids"].([]string), denied) {
				t.Fatal(err, denied)
			}
			return
		}
		var r *domain.Rejection
		if !errors.As(err, &r) || r.Code != code {
			t.Fatal(err, code)
		}
	}
	view(true, blocked, partial)
	if ids, err := f.auth.CheckMCPKnowledge(ctx, tenant, account, []string{mine, shared, mine}); err != nil || !slices.Equal(ids, []string{mine, shared}) {
		t.Fatal(ids, err)
	}
	check(nil, "invalid_knowledge_bases")
	check([]string{""}, "invalid_knowledge_bases")
	check(make([]string, 101), "invalid_knowledge_bases")
	check([]string{private, partial, "bad", pending}, "invalid_knowledge_bases", private, "bad", pending)
	check([]string{shared, partial, blocked}, "knowledge_base_agent_access_blocked", partial, blocked)
	policy := &knowledgeMCPPermissions{f: f, deny: partial}
	f.auth.Enterprise = policy
	f.auth.Config.RBACEnabled = true
	view(true, blocked)
	if len(policy.seen) != 2 || slices.Contains(policy.seen, private) {
		t.Fatal(policy.seen)
	}
	check([]string{partial, blocked}, "invalid_knowledge_bases", partial)
	policy.fail = true
	view(true)
	check([]string{mine}, "invalid_knowledge_bases", mine)
	pgtest.Exec(t, f.db, `insert into knowledge_agent_workspace_settings(tenant_id,enabled) values($1,false)`, tenant)
	policy.fail = false
	view(false, blocked)
	check([]string{mine}, "agent_access_disabled")
	pgtest.Exec(t, f.db, `delete from tenant_account_joins where account_id=$1`, account)
	view(false)
}

func TestMCPConnectionLimitScope(t *testing.T) {
	f := openTest(t)
	client := uuid.NewString()
	for _, r := range []struct {
		path, tenant, ref, kind string
		expired                 bool
	}{
		{domain.KnowledgeResource, f.tenant, client, "oauth", false},
		{domain.OriginalKnowledgeResource, f.tenant, uuid.NewString(), "oauth", false},
		{domain.KnowledgeResource, f.tenant, uuid.NewString(), "oauth", true},
		{domain.KnowledgeResource, f.tenant, client, "personal", false},
		{domain.OpenAPIResource, "", client, "oauth", false},
		{domain.OpenAPIResource, f.tenant, client, "oauth", false},
	} {
		pgtest.Exec(t, f.db, `insert into oauth_grants(id,account_id,tenant_id,kind,resource,name,scope,client_ref,expires_at)
    values(gen_random_uuid(),$1,nullif($2,'')::uuid,$3,$4,'client','test',$5,case when $6::boolean then now() end)`, f.owner, r.tenant, r.kind, r.path, r.ref, r.expired)
	}
	for _, r := range f.auth.MCPResources() {
		if n, err := f.auth.Accounts.CountOtherMCPConnections(t.Context(), f.owner, f.tenant, client, r.Paths()); err != nil || n != 1 {
			t.Error(r.Path, n, err)
		}
		if n, err := f.auth.Accounts.CountOtherMCPConnections(t.Context(), f.owner, "", uuid.NewString(), r.Paths()); err != nil || n != 2 {
			t.Error(r.Path, n, err)
		}
	}
}
