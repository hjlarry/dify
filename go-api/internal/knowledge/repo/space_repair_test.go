package repo_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type lifecycleRemote struct {
	usecase.LifecycleRemote
	listed []domain.RemoteSpace
	calls  int
}

func (f *lifecycleRemote) List(_ context.Context, _, _ string) ([]domain.RemoteSpace, error) {
	f.calls++
	return f.listed, nil
}

func TestSpaceLifecycleRepair(t *testing.T) {
	s, a, _ := spaceAdmin(t)
	ctx := t.Context()
	exec := func(sql string, values ...any) { t.Helper(); pgtest.Exec(t, s.Pool, sql, values...) }
	exec(`UPDATE knowledge_fs_control_spaces SET state='provisioning',knowledge_space_id=NULL,lifecycle_operation_id=gen_random_uuid() WHERE id=$1`, a.Control)
	other, remove := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO knowledge_fs_control_spaces(tenant_id,id,owner_account_id,state,lifecycle_operation_id,provisioning_key)
 VALUES($1,$2,$3,'provisioning',gen_random_uuid(),'second'),($1,$4,$3,'deleting',gen_random_uuid(),'cleanup')`, a.Tenant, other, a.Account, remove)
	stale, err := s.SpaceRepairs(ctx, 10)
	if err != nil || len(stale) != 3 {
		t.Fatal(stale, err)
	}
	items := map[string]domain.SpaceRepair{}
	for _, r := range stale {
		items[r.Control] = r
	}
	first := domain.RemoteSpace{ID: uuid.NewString(), ProvisioningKey: "seed", Revision: 2}
	second := domain.RemoteSpace{ID: uuid.NewString(), ProvisioningKey: "second", Revision: 3}
	if err := s.RepairSpace(ctx, items[a.Control], second); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal("wrong key", err)
	}
	exec(`UPDATE knowledge_fs_control_spaces SET state='error',resource_version=resource_version+1 WHERE id=$1`, other)
	if err := s.RepairSpace(ctx, items[other], second); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE knowledge_fs_control_spaces SET state='provisioning',resource_version=resource_version+1 WHERE id=$1 AND state='error' AND knowledge_space_id IS NULL`, other)
	f := &lifecycleRemote{listed: []domain.RemoteSpace{first, second, {ID: uuid.NewString(), ProvisioningKey: "unknown", Revision: 4}}}
	worker := usecase.SpaceLifecycle{Store: s, Remote: f, Batch: 10, Enabled: true, LeaseSeconds: 60}
	if err := worker.RunBatch(ctx); err != nil || f.calls != 1 {
		t.Fatal(f.calls, err)
	}
	var active, total int
	err = s.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state='active' AND ((id=$1 AND knowledge_space_id=$2 AND resource_version=1) OR (id=$3 AND knowledge_space_id=$4 AND resource_version=3))),count(*) FROM knowledge_fs_control_spaces`, a.Control, first.ID, other, second.ID).Scan(&active, &total)
	if err != nil || active != 2 || total != 3 {
		t.Fatal(active, total, err)
	}
	if err := s.RepairSpace(ctx, items[remove], domain.RemoteSpace{}); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.SpaceRepairs(ctx, 10); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	exec(`UPDATE knowledge_fs_lifecycle_outbox SET status='dead_letter',completed_at=now() WHERE control_space_id=$1`, remove)
	if err := worker.RunBatch(ctx); err != nil || f.calls != 1 {
		t.Fatal(f.calls, err)
	}
	job, err := s.ClaimLifecycle(ctx, false, 60)
	if err != nil || job == nil || job.Control != remove || job.Operation != "delete" || job.Target.OperationID != job.OperationID || job.Attempt != 1 {
		t.Fatal(job, err)
	}
}
