package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceProvision(t *testing.T) {
	ctx := t.Context()
	s, a, member := spaceAdmin(t)
	r := domain.ProvisionRequest{Name: "文档", Slug: "reports", LifecycleBinding: domain.LifecycleBinding{IdempotencyKey: "create-1"}}
	c := domain.SpaceCreation{Visibility: "partial_members", Members: []string{member}, Request: r}
	create := func(v domain.SpaceCreation) (domain.SpaceCreated, error) {
		return s.CreateSpace(ctx, domain.Scope{Tenant: a.Tenant, Account: a.Account}, v)
	}
	if _, err := s.CreateSpace(ctx, domain.Scope{Tenant: a.Tenant, Account: member}, domain.SpaceCreation{Request: r}); !errors.Is(err, domain.ErrProductAccess) {
		t.Fatal(err)
	}
	for _, ids := range [][]string{{a.Account}, {member, member}, {uuid.NewString()}, {}, {"bad"}} {
		bad := c
		bad.Members = ids
		if _, err := create(bad); !errors.Is(err, domain.ErrProductRequest) {
			t.Fatal(ids, err)
		}
	}
	done := make(chan domain.SpaceCreated, 16)
	for range cap(done) {
		go func() {
			got, err := create(c)
			if err != nil {
				t.Error(err)
			}
			done <- got
		}()
	}
	var created domain.SpaceCreated
	for range cap(done) {
		got := <-done
		if created.Control != "" && got != created {
			t.Error(got)
		}
		created = got
	}
	if created.Control == "" || !created.ModelSetupRequired || created.State != "provisioning" {
		t.Fatal(created)
	}
	check := func() {
		var ok bool
		err := s.Pool.QueryRow(ctx, `SELECT c.owner_account_id=$2 AND c.visibility='partial_members' AND c.lifecycle_operation_id=$3
 AND (SELECT count(*) FROM knowledge_fs_control_space_permissions WHERE control_space_id=c.id AND status='active'
 AND ((account_id=$2 AND role='owner') OR (account_id=$4 AND role='viewer')))=2
 AND (SELECT count(*) FROM knowledge_fs_control_spaces)=2
 AND (SELECT count(*) FROM knowledge_fs_lifecycle_outbox)=1
 AND o.operation_id=c.lifecycle_operation_id AND o.command_payload->>'name'='文档' AND o.command_payload->'initial_member_account_ids'->>0=$4::uuid::text
 AND p.service_api_enabled AND p.agent_enabled AND p.workflow_enabled AND NOT p.mcp_enabled AND p.personal_agent_enabled
 AND r.space_acl_epoch=0 AND r.revoke_sequence=0
 FROM knowledge_fs_control_spaces c JOIN knowledge_fs_lifecycle_outbox o ON o.control_space_id=c.id
 JOIN knowledge_fs_authorization_revisions r ON r.control_space_id=c.id
 JOIN knowledge_fs_external_access_policies p ON p.control_space_id=c.id WHERE c.id=$1`, created.Control, a.Account, created.OperationID, member).Scan(&ok)
		if err != nil || !ok {
			t.Fatal(err, ok)
		}
	}
	check()
	retry := c
	retry.Request.Name = "new"
	retry.Request.Model = domain.Object{"model": "embedding"}
	retry.Request.Profile = domain.Object{"rerank": domain.Object{"enabled": true, "model": domain.Object{"model": "rerank"}}}
	if got, err := create(retry); err != nil || got != created {
		t.Fatal(got, err)
	}
	for i := range 4 {
		bad := c
		switch i {
		case 0:
			bad.Visibility = "only_me"
			bad.Members = nil
		case 1:
			bad.Members = []string{uuid.NewString()}
		case 2:
			bad.Request.IdempotencyKey = "another"
		case 3:
			bad.Request.Slug = "another"
		}
		if _, err := create(bad); !errors.Is(err, domain.ErrProductConflict) {
			t.Fatal(i, err)
		}
	}
	check()
	retry.Request.Slug = "fresh"
	retry.Request.IdempotencyKey = "fresh"
	if got, err := create(retry); err != nil || got.ModelSetupRequired || got.Control == created.Control {
		t.Fatal(got, err)
	}
}
