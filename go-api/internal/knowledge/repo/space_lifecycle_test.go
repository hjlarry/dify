package repo_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func queueLifecycle(t *testing.T, s *repo.Store, a domain.SpaceSubject, kind string) string {
	t.Helper()
	id := uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO knowledge_fs_lifecycle_outbox(tenant_id,control_space_id,operation_id,operation,idempotency_key,command_payload,expected_control_space_version)
 VALUES($1,$2,$3,$4,$3::uuid::text,'{}',1)`, a.Tenant, a.Control, id, kind)
	return id
}

func TestSpaceLifecycleLease(t *testing.T) {
	ctx := t.Context()
	s, a, _ := spaceAdmin(t)
	op := queueLifecycle(t, s, a, "provision")
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_control_spaces SET lifecycle_operation_id=$1,state='provisioning',knowledge_space_id=NULL WHERE id=$2`, op, a.Control)
	if j, err := s.ClaimLifecycle(ctx, false, 60); j != nil || err != nil {
		t.Fatal(j, err)
	}
	jobs := make(chan *domain.LifecycleCommand, 16)
	for range cap(jobs) {
		go func() {
			j, err := s.ClaimLifecycle(ctx, true, 60)
			if err != nil {
				t.Error(err)
			}
			jobs <- j
		}()
	}
	var first *domain.LifecycleCommand
	for range cap(jobs) {
		if j := <-jobs; j != nil {
			if first != nil {
				t.Fatal("duplicate lease")
			}
			first = j
		}
	}
	if first == nil || first.OperationID != op || first.Attempt != 1 || first.Target.State != "provisioning" || first.RetrySeconds() != 2 {
		t.Fatal(first)
	}
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_lifecycle_outbox SET lease_expires_at=now()-interval '1 second' WHERE operation_id=$1`, op)
	second, err := s.ClaimLifecycle(ctx, true, 60)
	if err != nil || second == nil || second.Attempt != 2 || second.Worker == first.Worker || second.ID != first.ID {
		t.Fatal(second, err)
	}
	stale := domain.LifecycleResult{Provision: &domain.RemoteSpace{ID: uuid.NewString(), ProvisioningKey: "seed", Revision: 11}}
	if err := s.SettleLifecycle(ctx, *first, stale); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal(err)
	}
	var active bool
	if err := s.Pool.QueryRow(ctx, `SELECT state='provisioning' AND knowledge_space_id IS NULL FROM knowledge_fs_control_spaces WHERE id=$1`, a.Control).Scan(&active); err != nil || !active {
		t.Fatal(active, err)
	}
	valid := domain.LifecycleResult{Provision: &domain.RemoteSpace{ID: uuid.NewString(), ProvisioningKey: "seed", Revision: 1}}
	if err := s.SettleLifecycle(ctx, *second, valid); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleLifecycle(ctx, *second, valid); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal("already settled", err)
	}
	if err := s.Pool.QueryRow(ctx, `SELECT state='active' AND knowledge_space_id=$2 AND resource_version=1 FROM knowledge_fs_control_spaces WHERE id=$1`, a.Control, valid.Provision.ID).Scan(&active); err != nil || !active {
		t.Fatal(active, err)
	}
}

func TestSpaceLifecycleDeleteDuringProvision(t *testing.T) {
	ctx := t.Context()
	s, a, _ := spaceAdmin(t)
	provision := queueLifecycle(t, s, a, "provision")
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_control_spaces SET lifecycle_operation_id=$1,state='provisioning',knowledge_space_id=NULL WHERE id=$2`, provision, a.Control)
	claim := func(enabled bool) *domain.LifecycleCommand {
		t.Helper()
		j, err := s.ClaimLifecycle(ctx, enabled, 60)
		if err != nil || j == nil {
			t.Fatal(j, err)
		}
		return j
	}
	first := claim(true)
	del := queueLifecycle(t, s, a, "delete")
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_control_spaces SET lifecycle_operation_id=$1,state='deleting',resource_version=1 WHERE id=$2`, del, a.Control)
	space := domain.RemoteSpace{ID: uuid.NewString(), ProvisioningKey: "seed", Revision: 4}
	if err := s.SettleLifecycle(ctx, *first, domain.LifecycleResult{Provision: &space}); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal(err)
	}
	job := claim(false)
	if err := s.SettleLifecycle(ctx, *job, domain.LifecycleResult{CancelProvision: true, RemoteAbsent: true}); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal("in-flight provision superseded", err)
	}
	stale := *job
	stale.Worker = uuid.NewString()
	if err := s.RecoverDeletion(ctx, stale, space); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal(err)
	}
	if err := s.RecoverDeletion(ctx, *job, space); err != nil {
		t.Fatal(err)
	}
	job.Target.Remote = space.ID
	when := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	result := domain.LifecycleResult{Deletion: &domain.DeletionProgress{Revision: 5, Phase: "irreversible", IrreversibleAt: when}, Code: "REMOTE_DELETION_PENDING", Message: "pending"}
	if err := s.SettleLifecycle(ctx, *job, result); err != nil {
		t.Fatal(err)
	}
	if j, err := s.ClaimLifecycle(ctx, false, 60); err != nil || j != nil {
		t.Fatal(j, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_lifecycle_outbox SET next_attempt_at=now() WHERE operation_id=$1`, del)
	retry := claim(false)
	if retry.Target.Remote != space.ID || retry.Target.Revision != 4 || retry.Attempt != 2 {
		t.Fatal(retry)
	}
	if err := s.SettleLifecycle(ctx, *retry, domain.LifecycleResult{Deletion: &domain.DeletionProgress{Phase: "completed", Revision: 5}}); err != nil {
		t.Fatal(err)
	}
	var completed bool
	err := s.Pool.QueryRow(ctx, `SELECT state='deleted' AND knowledge_space_id=$2 AND resource_version=3 AND knowledge_space_revision=5 AND deletion_irreversible_at=$3 FROM knowledge_fs_control_spaces WHERE id=$1`, a.Control, space.ID, when).Scan(&completed)
	if err != nil || !completed {
		t.Fatal(err, completed)
	}
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_lifecycle_outbox SET lease_expires_at=now()-interval '1 second' WHERE operation_id=$1`, provision)
	if err := s.SettleLifecycle(ctx, *claim(true), domain.LifecycleResult{}); err != nil {
		t.Fatal(err)
	}
}

func TestSpaceLifecycleCancelUndelivered(t *testing.T) {
	ctx := t.Context()
	s, a, _ := spaceAdmin(t)
	pending := queueLifecycle(t, s, a, "provision")
	del := queueLifecycle(t, s, a, "delete")
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_control_spaces SET lifecycle_operation_id=$1,state='deleting',knowledge_space_id=NULL WHERE id=$2`, del, a.Control)
	j, err := s.ClaimLifecycle(ctx, false, 60)
	if err != nil || j == nil || j.OperationID != del || !j.Target.Unattempted {
		t.Fatal(err, j)
	}
	if err := s.SettleLifecycle(ctx, *j, domain.LifecycleResult{CancelProvision: true}); err != nil {
		t.Fatal(err)
	}
	var canceled bool
	err = s.Pool.QueryRow(ctx, `SELECT status='dead_letter' AND last_error_code='SUPERSEDED_BY_DELETE' AND attempt_count=0
 FROM knowledge_fs_lifecycle_outbox WHERE operation_id=$1`, pending).Scan(&canceled)
	if err != nil || !canceled {
		t.Fatal(err, canceled)
	}
}
