package repo_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestUpgradeWorkerLease(t *testing.T) {
	s, owner, _ := spaceAdmin(t)
	ctx := t.Context()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, query, args...) }
	id, ds := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO knowledge_fs_upgrade_jobs(id,tenant_id,old_dataset_id,requested_by_account_id,owner_account_id,
 idempotency_key,snapshot_at,config_snapshot,permission_snapshot,app_binding_snapshot,tag_ids_snapshot,celery_task_id)
 VALUES($1,$2,$3,$4,$4,'existing-job',now(),'{"name":"Old"}','{"visibility":"only_me"}','[]','[]','python-delivery')`, id, owner.Tenant, ds, owner.Account)
	claim := func() *domain.UpgradeStep {
		t.Helper()
		j, err := s.ClaimUpgrade(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	settle := func(j *domain.UpgradeStep, out domain.UpgradeOutcome) {
		t.Helper()
		if err := s.SettleUpgrade(ctx, *j, out); err != nil {
			t.Fatal(err)
		}
	}
	expire := func() {
		exec(`UPDATE knowledge_fs_upgrade_jobs SET updated_at=now()-interval '661 seconds' WHERE id=$1`, id)
	}
	if claim() != nil {
		t.Fatal("replaced active broker delivery")
	}
	expire()
	winners := make(chan *domain.UpgradeStep, 16)
	var wg sync.WaitGroup
	for range cap(winners) {
		wg.Go(func() {
			j, err := s.ClaimUpgrade(ctx)
			if err != nil {
				t.Error(err)
			} else if j != nil {
				winners <- j
			}
		})
	}
	wg.Wait()
	if len(winners) != 1 {
		t.Fatal("claims", len(winners))
	}
	j := <-winners
	if j.Job != id || j.Tenant != owner.Tenant || j.Owner != owner.Account || j.Dataset != ds || j.Config["name"] != "Old" || j.Stage != "validating" || claim() != nil {
		t.Fatal(j)
	}
	expire()
	if err := s.SettleUpgrade(ctx, *j, domain.UpgradeFailure("stale")); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal(err)
	}
	newer := claim()
	if newer == nil || newer.Receipt == j.Receipt {
		t.Fatal(newer)
	}
	if err := s.SettleUpgrade(ctx, *j, domain.UpgradeFailure("stale")); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal(err)
	}
	settle(newer, domain.UpgradeOutcome{Control: owner.Control, Pending: true, Next: "waiting_for_space", Profile: domain.Object{"version": "old"}})
	if claim() != nil {
		t.Fatal("early retry")
	}
	exec(`UPDATE knowledge_fs_upgrade_jobs SET updated_at=now()-interval '6 seconds' WHERE id=$1`, id)
	j = claim()
	if j == nil || j.Retries != 1 || j.Stage != "waiting_for_space" || j.Control != owner.Control || j.Profile["version"] != "old" || j.SpaceState != "active" {
		t.Fatal(j)
	}
	settle(j, domain.UpgradeOutcome{Next: "finalizing"})
	j = claim()
	if j == nil || j.Retries != 0 || j.Stage != "finalizing" {
		t.Fatal(j)
	}
	exec(`UPDATE knowledge_fs_upgrade_jobs SET total_sources=1 WHERE id=$1`, id)
	if err := s.SettleUpgrade(ctx, *j, j.Finalize()); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal("incomplete handoff", err)
	}
	exec(`UPDATE knowledge_fs_upgrade_jobs SET completed_sources=1 WHERE id=$1`, id)
	settle(j, j.Finalize())
	if claim() != nil {
		t.Fatal("repeated terminal job")
	}
	v, err := s.UpgradeJob(ctx, domain.Scope{Tenant: j.Tenant, Dataset: j.Dataset}, id)
	if err != nil || v.Status != "succeeded" || v.CompletedAt == nil || v.Stage != "completed" {
		t.Fatal(v, err)
	}
	exec(`UPDATE knowledge_fs_upgrade_jobs SET status='queued',stage='waiting_for_space',celery_task_id='go:retry:360',updated_at=now()-interval '6 seconds' WHERE id=$1`, id)
	j = claim()
	settle(j, domain.UpgradeOutcome{Pending: true})
	v, err = s.UpgradeJob(ctx, domain.Scope{Tenant: j.Tenant, Dataset: j.Dataset}, id)
	if err != nil || v.Status != "failed" || v.CompletedAt == nil || v.LastErrorCode == nil || *v.LastErrorCode != "KnowledgeFSUpgradeNotReadyError" {
		t.Fatal(v, err)
	}
}
