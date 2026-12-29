package repo_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestMemberRemoval(t *testing.T) {
	pg, ctx := pgtest.Open(t), t.Context()
	s := repo.New(pg, "")
	tenant, other, owner, member, admin, space, secondary, untouched := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, pg, query, args...) }
	exec("INSERT INTO tenants(id,name) VALUES($1,'Test'),($2,'Other')", tenant, other)
	exec("INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','owner@example.org','active'),($2,'Guest','guest@example.org','active'),($3,'Admin','admin@example.org','active')", owner, member, admin)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner'),($1,$3,'normal'),($1,$4,'admin'),($5,$3,'owner')", tenant, owner, member, admin, other)
	for _, id := range []string{tenant, other} {
		exec("INSERT INTO apps(tenant_id,name,mode,enable_site,enable_api,maintainer) VALUES($1,'App','chat',true,true,$2)", id, member)
		exec("INSERT INTO datasets(tenant_id,name,created_by,maintainer) VALUES($1,'Dataset',$2,$2)", id, member)
	}
	for _, id := range []string{space, secondary, untouched} {
		who := owner
		if id == space {
			who = member
		}
		exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,knowledge_space_id,knowledge_space_revision,owner_account_id,state,resource_version,provisioning_key)
   VALUES($1,$2,gen_random_uuid(),9,$3,'active',20,$4)`, id, tenant, who, id)
		exec("INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id,membership_epoch,space_acl_epoch) VALUES($1,$2,3,4)", tenant, id)
		if id != untouched {
			exec("INSERT INTO knowledge_fs_control_space_permissions(tenant_id,control_space_id,account_id,role,revision) VALUES($1,$2,$3,'editor',7)", tenant, id, member)
		}
	}
	exec(`INSERT INTO knowledge_fs_control_space_permissions(tenant_id,control_space_id,account_id,role,status,revision,revoked_at,revoked_by_account_id)
  VALUES($1,$2,$3,'editor','revoked',3,CURRENT_TIMESTAMP,$4)`, tenant, space, owner, member)
	exec(`INSERT INTO knowledge_fs_capability_issuance_audits(tenant_id,control_space_id,trace_id,jti_hash,claims_summary)
            VALUES($1,$2,'trace',$3,$4)`, tenant, space, uuid.NewString(), map[string]string{"subject": "dify-account:" + member, "caller_kind": "interactive", "grant_id": uuid.NewString()})
	m, err := s.MemberTarget(ctx, tenant, admin, member)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	failed := errors.New("failed to revoke")
	revoke := func(context.Context) error { calls++; return failed }
	exec("UPDATE knowledge_fs_authorization_revisions SET space_acl_epoch=9007199254740991 WHERE control_space_id=$1", space)
	if err = s.RemoveMember(ctx, m, false, revoke); !errors.Is(err, domain.ErrUnavailable) || calls != 0 {
		t.Fatal("epoch exhaustion", err, calls)
	}
	exec("UPDATE knowledge_fs_authorization_revisions SET space_acl_epoch=4 WHERE control_space_id=$1", space)
	if err = s.RemoveMember(ctx, m, false, revoke); !errors.Is(err, failed) || calls != 1 {
		t.Fatal("invalidation", err, calls)
	}
	check := func(query string, want int, args ...any) {
		t.Helper()
		var count int
		if err := pg.QueryRow(ctx, "SELECT count(*) FROM "+query, args...).Scan(&count); err != nil || count != want {
			t.Fatalf("%s got %d, want %d: %v", query, count, want, err)
		}
	}
	check("knowledge_fs_control_spaces WHERE owner_account_id=$1 AND resource_version=20", 1, member)
	check("knowledge_fs_lifecycle_outbox WHERE tenant_id=$1", 0, tenant)
	check("apps WHERE maintainer=$1", 2, member)
	check("datasets WHERE maintainer=$1", 2, member)
	failed = nil
	if err = s.RemoveMember(ctx, m, false, revoke); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	if err = s.RemoveMember(ctx, m, false, revoke); !errors.Is(err, domain.ErrMemberMissing) || calls != 2 {
		t.Fatal("removed join", err)
	}
	check("tenant_account_joins WHERE account_id=$1 AND tenant_id=$2", 0, member, tenant)
	check("tenant_account_joins WHERE account_id=$1 AND tenant_id=$2", 1, member, other)
	for _, table := range []string{"apps", "datasets"} {
		check(table+" WHERE tenant_id=$1 AND maintainer=$2", 1, tenant, owner)
		check(table+" WHERE tenant_id=$1 AND maintainer=$2", 1, other, member)
	}
	check("knowledge_fs_control_spaces WHERE owner_account_id=$1 AND resource_version=21 AND id=$2", 1, owner, space)
	check("knowledge_fs_authorization_revisions WHERE tenant_id=$1 AND membership_epoch=4 AND space_acl_epoch=CASE WHEN control_space_id=$2 THEN 4 ELSE 5 END", 3, tenant, untouched)
	check("knowledge_fs_control_space_permissions WHERE account_id=$1 AND status='revoked' AND revision=8 AND revoked_at IS NOT NULL AND revoked_by_account_id=$2", 2, member, admin)
	check("knowledge_fs_control_space_permissions WHERE account_id=$1 AND role='owner' AND status='active' AND revision=4 AND revoked_at IS NULL AND revoked_by_account_id IS NULL", 1, owner)
	check("knowledge_fs_lifecycle_outbox WHERE tenant_id=$1 AND expected_control_space_version=21 AND command_payload->>'reason_code'='workspace_membership_removed'", 1, tenant)
}
