package repo_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestMemberChange(t *testing.T) {
	pg, ctx := pgtest.Open(t), t.Context()
	s := repo.New(pg, "")
	tenant, owner, member, space, remote := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, pg, query, args...) }
	exec("INSERT INTO tenants(id,name) VALUES($1,'Test')", tenant)
	exec("INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','owner@example.org','active'),($2,'Guest','guest@example.org','active')", owner, member)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner'),($1,$3,'normal')", tenant, owner, member)
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,knowledge_space_id,knowledge_space_revision,owner_account_id,state,resource_version,provisioning_key)
        VALUES($1,$2,$3,9,$4,'active',20,'space')`, space, tenant, remote, owner)
	exec("INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id,membership_epoch,revoke_sequence) VALUES($1,$2,3,10)", tenant, space)
	target := func() domain.MemberTarget {
		t.Helper()
		v, err := s.MemberTarget(ctx, tenant, owner, member)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if _, err := s.MemberTarget(ctx, uuid.NewString(), owner, member); !errors.Is(err, domain.ErrMemberMissing) {
		t.Fatal(err)
	}
	stale := target()
	exec("DELETE FROM tenant_account_joins WHERE tenant_id=$1 AND account_id=$2", tenant, member)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')", tenant, member)
	if err := s.ChangeMemberRole(ctx, stale, "admin", false); !errors.Is(err, domain.ErrMembershipChanged) {
		t.Fatal("new join", err)
	}
	current := target()
	grant, second := uuid.NewString(), uuid.NewString()
	principal := "dify-account:" + member
	audit := func(id, subject, kind string, extra map[string]any) {
		t.Helper()
		if extra == nil {
			extra = map[string]any{}
		}
		extra["subject"], extra["caller_kind"], extra["grant_id"] = subject, kind, id
		payload, _ := json.Marshal(extra)
		exec(`INSERT INTO knowledge_fs_capability_issuance_audits(tenant_id,control_space_id,trace_id,jti_hash,claims_summary)
            VALUES($1,$2,'trace',$3,$4)`, tenant, space, uuid.NewString(), payload)
	}
	audit("not-a-uuid", principal, "interactive", nil)
	if err := s.ChangeMemberRole(ctx, current, "admin", false); !errors.Is(err, domain.ErrUnavailable) || target().Role != "normal" {
		t.Fatal("malformed grant did not roll back", err)
	}
	exec("DELETE FROM knowledge_fs_capability_issuance_audits WHERE tenant_id=$1", tenant)
	audit("namespace", principal, "interactive", map[string]any{"operation_id": "batchKnowledgeSpaceProductSummaries", "resource_type": "namespace", "resource_id": tenant, "namespace_id": tenant, "control_space_id": space})
	audit(grant, principal, "interactive", nil)
	audit("ignored", "dify-account:"+uuid.NewString(), "interactive", nil)
	audit("ignored", principal, "workflow", nil)
	for _, id := range []string{grant, second} {
		exec(`INSERT INTO knowledge_fs_capability_issuance_reservations(tenant_id,control_space_id,grant_id,trace_id,subject,caller_kind,request_summary)
            VALUES($1,$2,$3,'trace',$4::text,'interactive',json_build_object('subject',$4::text,'caller_kind','interactive'))`, tenant, space, id, principal)
	}
	if err := s.ChangeMemberRole(ctx, current, "admin", false); err != nil || target().Role != "admin" {
		t.Fatal("role change", err)
	}
	var epoch, seq, total int
	if err := pg.QueryRow(ctx, `SELECT membership_epoch,revoke_sequence,(SELECT count(*) FROM knowledge_fs_lifecycle_outbox WHERE tenant_id=$1)
        FROM knowledge_fs_authorization_revisions WHERE tenant_id=$1 AND control_space_id=$2`, tenant, space).Scan(&epoch, &seq, &total); err != nil || epoch != 4 || seq != 12 || total != 2 {
		t.Fatal(epoch, seq, total, err)
	}
	for i, id := range []string{grant, second} {
		event := uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprintf("dify-kfs-revoke:%s:%s:%s:%d", tenant, space, id, i+11))).String()
		var op, key string
		var data map[string]any
		if err := pg.QueryRow(ctx, `SELECT operation,idempotency_key,command_payload FROM knowledge_fs_lifecycle_outbox
         WHERE tenant_id=$1 AND operation_id=$2 AND status='pending' AND expected_control_space_version=20 AND expected_knowledge_space_revision=9`, tenant, event).Scan(&op, &key, &data); err != nil || op != "revoke" || len(data) != 9 || data["event_id"] != event || data["grant_id"] != id || data["principal"] != principal ||
			data["knowledge_space_id"] != remote || data["reason_code"] != "workspace_role_changed" || data["idempotency_key"] != key || key != fmt.Sprintf("kfs-revoke:%s:%d:%s", space, i+11, id) {
			t.Fatal("revocation command", err, data)
		}
	}
	if err := s.ChangeMemberRole(ctx, current, "normal", false); !errors.Is(err, domain.ErrMemberRoleAssigned) {
		t.Fatal(err)
	}
	current = target()
	audit(uuid.NewString(), "dify-account:"+owner, "interactive", nil)
	if err := s.ChangeMemberRole(ctx, current, "owner", false); err != nil {
		t.Fatal("transfer", err)
	}
	if v := target(); v.Role != "owner" || v.ActorRole != "normal" {
		t.Fatal("owner transition")
	}
	if err := s.ChangeMemberRole(ctx, current, "editor", false); !errors.Is(err, domain.ErrMembershipChanged) {
		t.Fatal("stale operator", err)
	}
	if err := s.ChangeMemberRole(ctx, target(), "editor", true); !errors.Is(err, domain.ErrMemberDenied) {
		t.Fatal("owner downgrade", err)
	}
	if err := s.InvalidateRoles(ctx, tenant, member); err != nil {
		t.Fatal("member-scoped invalidation", err)
	}
	if err := s.InvalidateRoles(ctx, tenant, ""); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal("workspace ignored invalid grant", err)
	}
	exec("DELETE FROM knowledge_fs_capability_issuance_audits WHERE tenant_id=$1 AND claims_summary->>'grant_id'='ignored'", tenant)
	// Two distinct member grants and the previous owner's grant must all be revoked.
	if err := s.InvalidateRoles(ctx, tenant, ""); err != nil {
		t.Fatal(err)
	}
	if err := pg.QueryRow(ctx, `SELECT count(*),count(DISTINCT command_payload->>'grant_id') FROM knowledge_fs_lifecycle_outbox WHERE tenant_id=$1 AND command_payload->>'reason_code'='workspace_rbac_role_changed'`, tenant).Scan(&total, &seq); err != nil || total != 3 || seq != 3 {
		t.Fatal("RBAC role invalidation", total, err)
	}
}

func TestJoinWorkspaceMember(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	s := repo.New(db, t.TempDir())
	tenant, owner, id, space := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, db, query, args...) }
	exec("INSERT INTO tenants(id,name) VALUES($1,'Office')", tenant)
	exec("INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','owner@example.org','active'),($2,'New','New@example.org','uninitialized')", owner, id)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", tenant, owner)
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,knowledge_space_id,knowledge_space_revision,owner_account_id,state,resource_version,provisioning_key)
 VALUES($1,$2,$3,9,$4,'active',20,'space')`, space, tenant, uuid.NewString(), owner)
	input := domain.InnerMember{Tenant: tenant, Account: id, Email: "new@example.org", Role: "normal"}
	if _, err := s.JoinWorkspaceMember(ctx, input); !errors.Is(err, domain.ErrAccountMissing) {
		t.Fatal(err)
	}
	input.Email = "New@example.org"
	if created, err := s.JoinWorkspaceMember(ctx, input); !errors.Is(err, domain.ErrUnavailable) || created {
		t.Fatal("missing authorization state", created, err)
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT status='uninitialized' AND NOT EXISTS(SELECT 1 FROM tenant_account_joins WHERE account_id=$1) FROM accounts WHERE id=$1`, id).Scan(&ok); err != nil || !ok {
		t.Fatal("partial mutation", err)
	}
	exec("INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id,membership_epoch,revoke_sequence) VALUES($1,$2,3,10)", tenant, space)
	type reply struct {
		added bool
		err   error
	}
	done := make(chan reply, 8)
	for range cap(done) {
		go func() { added, err := s.JoinWorkspaceMember(ctx, input); done <- reply{added, err} }()
	}
	count := 0
	for range cap(done) {
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.added {
			count++
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
	check := func(role string, epoch, outbox int) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT a.status='active' AND a.initialized_at IS NOT NULL AND NOT j.current AND j.role=$3 AND r.membership_epoch=$4
 AND (SELECT count(*) FROM knowledge_fs_lifecycle_outbox WHERE tenant_id=$1)=$5
 FROM tenant_account_joins j JOIN accounts a ON j.account_id=a.id JOIN knowledge_fs_authorization_revisions r ON r.tenant_id=j.tenant_id
 WHERE j.tenant_id=$1 AND j.account_id=$2`, tenant, id, role, epoch, outbox).Scan(&ok); err != nil || !ok {
			t.Fatal("membership mismatch", role, err)
		}
	}
	check("normal", 4, 0)
	claims, _ := json.Marshal(map[string]string{"subject": "dify-account:" + id, "caller_kind": "interactive", "grant_id": uuid.NewString()})
	exec("INSERT INTO knowledge_fs_capability_issuance_audits(tenant_id,control_space_id,trace_id,jti_hash,claims_summary) VALUES($1,$2,'trace','key',$3)", tenant, space, claims)
	input.Role = "editor"
	if created, err := s.JoinWorkspaceMember(ctx, input); err != nil || created {
		t.Fatal(created, err)
	}
	check("editor", 5, 1)
	exec("DELETE FROM knowledge_fs_authorization_revisions WHERE tenant_id=$1", tenant)
	input.Role = "admin"
	if _, err := s.JoinWorkspaceMember(ctx, input); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal(err)
	}
	if target, err := s.MemberTarget(ctx, tenant, owner, id); err != nil || target.Role != "editor" {
		t.Fatal("failed rollback", err)
	}
}
