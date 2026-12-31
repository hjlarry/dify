package repo_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/spaceaccess"
)

func spaceAdmin(t *testing.T) (*repo.Store, domain.SpaceSubject, string) {
	t.Helper()
	db := pgtest.Open(t)
	tenant, owner, member, space := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(s string, args ...any) { t.Helper(); pgtest.Exec(t, db, s, args...) }
	exec(`INSERT INTO tenants(id,name) VALUES ($1,'tenant')`, tenant)
	exec(`INSERT INTO accounts(id,name,email,status) VALUES($1,'owner','owner@example.org','active'),($2,'viewer','viewer@example.org','active')`, owner, member)
	exec(`INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner'),($1,$3,'normal')`, tenant, owner, member)
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state) VALUES($1,$2,$3,'seed',gen_random_uuid(),'active')`, space, tenant, owner)
	exec(`INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id) VALUES($1,$2)`, tenant, space)
	exec(`INSERT INTO knowledge_fs_workspace_cutover_ledgers(id,tenant_id,phase,freeze_at,cutover_at,product_routes_enabled,capability_v2_enabled,integrated_mode_enabled,legacy_acl_read_only,source_revision_watermark,applied_revision_watermark) VALUES(gen_random_uuid(),$1,'observing',now(),now(),true,true,true,true,'{}','{}')`, tenant)
	keys, _ := (commercial.CommunityPorts{}).KnowledgeSpacePermissions(t.Context(), tenant, owner, []string{space})
	return &repo.Store{Pool: db}, domain.SpaceSubject{Tenant: tenant, Account: owner, Control: space, Permissions: keys[space]}, member
}

func grantAudit(t *testing.T, s *repo.Store, a domain.SpaceSubject, principal, kind, grant string) {
	t.Helper()
	pgtest.Exec(t, s.Pool, `INSERT INTO knowledge_fs_capability_issuance_audits(tenant_id,control_space_id,trace_id,jti_hash,claims_summary)
 VALUES ($1,$2,gen_random_uuid()::text,gen_random_uuid()::text,json_build_object('subject',$3::text,'caller_kind',$4::text,'grant_id',$5::text))`, a.Tenant, a.Control, principal, kind, grant)
}

func TestSpaceAdminMembers(t *testing.T) {
	ctx := t.Context()
	s, a, id := spaceAdmin(t)
	actor := a
	actor.Account = id
	change := []domain.SpaceMember{{Account: id, Role: "owner"}}
	for _, invalid := range [][]domain.SpaceMember{{{Account: a.Account, Role: "viewer"}}, {{Account: uuid.NewString(), Role: "viewer"}}, {change[0], change[0]}} {
		if _, err := s.SpaceMembers(ctx, a, invalid); !errors.Is(err, domain.ErrProductRequest) {
			t.Fatal(invalid, err)
		}
	}
	for i := range 2 {
		rows, err := s.SpaceMembers(ctx, a, change)
		if err != nil || len(rows) != 1 || rows[0].Status != "active" || rows[0].Revision != 0 {
			t.Fatalf("write %d %v %v", i, rows, err)
		}
	}
	if _, err := s.SpaceMembers(ctx, actor, nil); !errors.Is(err, domain.ErrProductSpace) {
		t.Fatal("private", err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_control_spaces SET visibility='partial_members' WHERE id=$1`, a.Control)
	if _, err := s.SpaceMembers(ctx, actor, nil); err != nil {
		t.Fatal(err)
	}
	grantAudit(t, s, a, "dify-account:"+id, "interactive", uuid.NewString())
	grantAudit(t, s, a, "dify-account:"+a.Account, "interactive", uuid.NewString())
	change[0].Role = "editor"
	rows, err := s.SpaceMembers(ctx, a, change)
	if err != nil || len(rows) != 1 || rows[0].Revision != 1 {
		t.Fatal(rows, err)
	}
	if _, err = s.SpaceMembers(ctx, actor, nil); !errors.Is(err, domain.ErrProductAccess) {
		t.Fatal("editor", err)
	}
	rows, err = s.SpaceMembers(ctx, a, []domain.SpaceMember{})
	if err != nil || len(rows) != 1 || rows[0].Revision != 2 || rows[0].Status != "revoked" {
		t.Fatal(rows, err)
	}
	rows, err = s.SpaceMembers(ctx, a, change)
	if err != nil || len(rows) != 1 || rows[0].Revision != 3 || rows[0].Status != "active" {
		t.Fatal(rows, err)
	}
	var reasons []string
	if err = s.Pool.QueryRow(ctx, `SELECT array_agg(command_payload->>'reason_code' ORDER BY (command_payload->>'revoke_sequence')::bigint)
 FROM knowledge_fs_lifecycle_outbox WHERE control_space_id=$1`, a.Control).Scan(&reasons); err != nil || !reflect.DeepEqual(reasons, []string{"permission_role_narrowed", "permission_revoked"}) {
		t.Fatal(reasons, err)
	}
	grantAudit(t, s, a, "dify-account:"+id, "interactive", "malformed")
	if _, err = s.SpaceMembers(ctx, a, []domain.SpaceMember{}); !errors.Is(err, spaceaccess.ErrInconsistent) {
		t.Fatal(err)
	}
	after, err := s.SpaceMembers(ctx, a, nil)
	if err != nil || !reflect.DeepEqual(after, rows) {
		t.Fatal("rolled back", after, err)
	}
}

func TestSpaceAdminChannels(t *testing.T) {
	s, a, member := spaceAdmin(t)
	ctx := t.Context()
	initial, err := s.SpacePolicy(ctx, a, nil)
	if err != nil || !initial.Personal || initial.Revision != 0 {
		t.Fatal(initial, err)
	}
	block := false
	blocked, err := s.SpacePolicy(ctx, a, &domain.SpaceExternalChange{Personal: &block})
	if err != nil || blocked.Personal || blocked.Revision != 1 {
		t.Fatal(blocked, err)
	}
	var start, end int64
	if err = s.Pool.QueryRow(ctx, `SELECT external_access_epoch FROM knowledge_fs_authorization_revisions WHERE control_space_id=$1`, a.Control).Scan(&start); err != nil {
		t.Fatal(err)
	}
	channels := domain.SpaceChannels{MCP: true, Service: true, Agent: true, Workflow: true}
	on, err := s.SpacePolicy(ctx, a, &domain.SpaceExternalChange{SpaceChannels: channels})
	if err != nil || on.Personal || on.Revision != 2 {
		t.Fatal(on, err)
	}
	for _, kind := range []string{"service", "mcp", "agent", "workflow", "interactive"} {
		grantAudit(t, s, a, "dify-account:"+member, kind, uuid.NewString())
	}
	grantAudit(t, s, a, "other", "workflow", "bad")
	if _, err = s.SpacePolicy(ctx, a, &domain.SpaceExternalChange{}); !errors.Is(err, spaceaccess.ErrInconsistent) {
		t.Fatal(err)
	}
	if state, err := s.SpacePolicy(ctx, a, nil); err != nil || state != on {
		t.Fatal(state, err)
	}
	pgtest.Exec(t, s.Pool, `DELETE FROM knowledge_fs_capability_issuance_audits WHERE claims_summary->>'subject'='other'`)
	result := make(chan error, 16)
	for range cap(result) {
		go func() {
			off, err := s.SpacePolicy(ctx, a, &domain.SpaceExternalChange{})
			if err == nil && off != (domain.SpaceExternalAccess{Revision: 3}) {
				err = errors.New("repeated policy transition")
			}
			result <- err
		}()
	}
	for range cap(result) {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	var jobs int
	if err = s.Pool.QueryRow(ctx, `SELECT external_access_epoch,(SELECT count(*) FROM knowledge_fs_lifecycle_outbox WHERE control_space_id=$1 AND command_payload->>'reason_code'='external_access_revoked')
 FROM knowledge_fs_authorization_revisions WHERE control_space_id=$1`, a.Control).Scan(&end, &jobs); err != nil || end-start != 2 || jobs != 4 {
		t.Fatal(start, end, jobs, err)
	}
}

func TestSpaceVisibilityRevoke(t *testing.T) {
	ctx := t.Context()
	s, a, member := spaceAdmin(t)
	editor := a
	editor.Account = member
	if _, err := s.SpaceMembers(ctx, a, []domain.SpaceMember{{Account: member, Role: "editor"}}); err != nil {
		t.Fatal(err)
	}
	owner, selected, other := "dify-account:"+a.Account, "dify-account:"+member, "dify-account:"+uuid.NewString()
	first, last := min(selected, other), max(selected, other)
	for _, principal := range []string{owner, selected, other} {
		grantAudit(t, s, a, principal, "interactive", uuid.NewString())
	}
	grantAudit(t, s, a, other, "agent", uuid.NewString())
	check := func(visibility string, version, epoch int, principals ...string) {
		t.Helper()
		var mode string
		var gotVersion, gotEpoch int
		var got []string
		err := s.Pool.QueryRow(ctx, `SELECT c.visibility,c.resource_version,r.space_acl_epoch,
(SELECT array_agg(command_payload->>'principal' ORDER BY (command_payload->>'revoke_sequence')::bigint)
FROM knowledge_fs_lifecycle_outbox WHERE control_space_id=c.id AND command_payload->>'reason_code'='visibility_narrowed')
FROM knowledge_fs_control_spaces c JOIN knowledge_fs_authorization_revisions r ON r.control_space_id=c.id WHERE c.id=$1`, a.Control).Scan(&mode, &gotVersion, &gotEpoch, &got)
		if err != nil || mode != visibility || gotVersion != version || gotEpoch != epoch || !reflect.DeepEqual(got, principals) {
			t.Fatal(err, mode, gotVersion, gotEpoch, got)
		}
	}
	set := func(mode string) {
		t.Helper()
		if err := s.SetSpaceVisibility(ctx, a, mode); err != nil {
			t.Fatal(err)
		}
	}
	check("only_me", 0, 1)
	if _, err := s.EditableSpace(ctx, editor); !errors.Is(err, domain.ErrProductSpace) {
		t.Fatal(err)
	}
	set("all_team_members")
	set("all_team_members")
	check("all_team_members", 1, 2)
	if _, err := s.EditableSpace(ctx, editor); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSpaceVisibility(ctx, editor, "only_me"); !errors.Is(err, domain.ErrProductAccess) {
		t.Fatal(err)
	}
	set("partial_members")
	check("partial_members", 2, 3, other)
	set("only_me")
	check("only_me", 3, 4, other, selected)
	set("all_team_members")
	set("only_me")
	check("only_me", 5, 6, other, selected, first, last)
	set("all_team_members")
	grantAudit(t, s, a, other, "interactive", "broken")
	if err := s.SetSpaceVisibility(ctx, a, "only_me"); !errors.Is(err, spaceaccess.ErrInconsistent) {
		t.Fatal(err)
	}
	check("all_team_members", 6, 7, other, selected, first, last)
}

func TestSpaceUpdateRevision(t *testing.T) {
	ctx := t.Context()
	s, a, member := spaceAdmin(t)
	remote, err := s.EditableSpace(ctx, a)
	if err != nil || remote == "" {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.SetSpaceBackground(ctx, a, "#ABCDEF"); err != nil {
			t.Fatal(err)
		}
	}
	viewer := a
	viewer.Account = member
	if err = s.SetSpaceBackground(ctx, viewer, "#123456"); !errors.Is(err, domain.ErrProductSpace) {
		t.Fatal(err)
	}
	if err = s.AdvanceSpaceRevision(ctx, a, uuid.NewString(), 100); !errors.Is(err, domain.ErrProductOperation) {
		t.Fatal(err)
	}
	if err = s.AdvanceSpaceRevision(ctx, a, remote, 0); !errors.Is(err, domain.ErrProductOperation) {
		t.Fatal(err)
	}
	results := make(chan error, 16)
	for i := 1; i <= 16; i++ {
		go func() { results <- s.AdvanceSpaceRevision(ctx, a, remote, int64(i)) }()
	}
	for range 16 {
		if err = <-results; err != nil {
			t.Fatal(err)
		}
	}
	var version int
	query := `SELECT resource_version FROM knowledge_fs_control_spaces WHERE id=$1 AND knowledge_space_revision=16 AND last_synced_at IS NOT NULL AND icon_background='#ABCDEF'`
	if err = s.Pool.QueryRow(ctx, query, a.Control).Scan(&version); err != nil || version < 2 || version > 17 {
		t.Fatal(version, err)
	}
	for _, rev := range []int64{16, 1} {
		if err = s.AdvanceSpaceRevision(ctx, a, remote, rev); err != nil {
			t.Fatal(err)
		}
	}
	var current int
	if err = s.Pool.QueryRow(ctx, query, a.Control).Scan(&current); err != nil || current != version {
		t.Fatal(current, version, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_control_spaces SET state='deleting' WHERE id=$1`, a.Control)
	if err = s.AdvanceSpaceRevision(ctx, a, remote, 17); !errors.Is(err, domain.ErrProductOperation) {
		t.Fatal(err)
	}
}

func TestSpaceAdministrationScope(t *testing.T) {
	s, a, _ := spaceAdmin(t)
	ctx := t.Context()
	for _, field := range []string{"tenant", "account", "control", "invalid"} {
		other := a
		switch field {
		case "tenant":
			other.Tenant = uuid.NewString()
		case "account":
			other.Account = uuid.NewString()
		case "control":
			other.Control = uuid.NewString()
		case "invalid":
			other.Control = "missing"
		}
		if _, err := s.SpacePolicy(ctx, other, nil); err == nil {
			t.Error("unscoped read", field)
		}
		if _, err := s.SpacePolicy(ctx, other, &domain.SpaceExternalChange{}); err == nil {
			t.Error("unscoped write", field)
		}
	}
	if n, err := s.LinkedAppCount(ctx, a, uuid.NewString()); n != 0 || !errors.Is(err, domain.ErrProductSpace) {
		t.Fatal(n, err)
	}
	for _, change := range []domain.SpaceAppBindingChange{
		{App: "invalid", Channel: "agent"}, {App: uuid.NewString(), Channel: "other"},
		{App: uuid.NewString(), Channel: "workflow"}, {App: uuid.NewString(), Channel: "agent", Revoke: true},
	} {
		if _, err := s.SpaceAppBindings(ctx, a, &change); !errors.Is(err, domain.ErrProductRequest) {
			t.Fatal(change, err)
		}
	}
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_workspace_cutover_ledgers SET product_routes_enabled=false WHERE tenant_id=$1`, a.Tenant)
	if _, err := s.SpaceMembers(ctx, a, nil); !errors.Is(err, domain.ErrProductOperation) {
		t.Fatal(err)
	}
}
