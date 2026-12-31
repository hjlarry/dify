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

func TestSpaceCutoverLedger(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	store := &repo.Store{Pool: db}
	tenant, owner := uuid.NewString(), uuid.NewString()
	exec := func(s string, args ...any) { t.Helper(); pgtest.Exec(t, db, s, args...) }
	exec(`INSERT INTO tenants(id,name) VALUES($1,'local')`, tenant)
	exec(`INSERT INTO accounts(id,name,email,status) VALUES($1,'owner','owner@example.org','active')`, owner)
	blocked := func() {
		t.Helper()
		if c, err := store.NextCutover(ctx, tenant, nil); !errors.Is(err, domain.ErrProductOperation) || c != nil {
			t.Fatalf("expected a closed gate, got %+v, %v", c, err)
		}
	}
	blocked()
	exec(`INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')`, tenant, owner)
	exec(`INSERT INTO knowledge_fs_control_spaces(tenant_id,owner_account_id,provisioning_key) VALUES($1,$2,'imported')`, tenant, owner)
	blocked()
	exec(`DELETE FROM knowledge_fs_control_spaces WHERE tenant_id=$1`, tenant)
	race := func(receipt *domain.CutoverReceipt, want *domain.CutoverCommand) {
		t.Helper()
		type step struct {
			next *domain.CutoverCommand
			err  error
		}
		steps := make(chan step, 12)
		for range cap(steps) {
			go func() { next, err := store.NextCutover(ctx, tenant, receipt); steps <- step{next, err} }()
		}
		for range cap(steps) {
			got := <-steps
			if got.err != nil || (got.next == nil) != (want == nil) || want != nil && *got.next != *want {
				t.Errorf("want %+v, got %+v %v", want, got.next, got.err)
			}
		}
		if t.Failed() {
			t.FailNow()
		}
	}
	freeze, _ := domain.EmptyCutover(tenant, domain.FreezeWorkspace, 5)
	activate, _ := domain.EmptyCutover(tenant, domain.ActivateWorkspace, 7)
	race(nil, &freeze)
	exec(`INSERT INTO knowledge_fs_migration_issues(tenant_id,ledger_id,issue_key,kind,details)
 SELECT tenant_id,id,'pending','migration','{}' FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1`, tenant)
	blocked()
	exec(`UPDATE knowledge_fs_migration_issues SET status='resolved' WHERE tenant_id=$1`, tenant)
	exec(`UPDATE knowledge_fs_workspace_cutover_ledgers SET source_task_watermark=1 WHERE tenant_id=$1`, tenant)
	blocked()
	exec(`UPDATE knowledge_fs_workspace_cutover_ledgers SET source_task_watermark=0 WHERE tenant_id=$1`, tenant)
	ack := domain.CutoverAck{Effective: time.Now(), Updated: time.Now(), Applied: true}
	race(&domain.CutoverReceipt{Command: activate, Ack: ack}, &freeze)
	if _, err := store.NextCutover(ctx, tenant, &domain.CutoverReceipt{Command: freeze}); !errors.Is(err, domain.ErrProductOperation) {
		t.Fatal(err)
	}
	race(&domain.CutoverReceipt{Command: freeze, Ack: ack}, &activate)
	if ready, err := store.SpaceReady(ctx, tenant); ready || err != nil {
		t.Fatal(ready, err)
	}
	store = &repo.Store{Pool: db}
	race(nil, &activate)
	ack.Replayed, ack.Applied = true, false
	race(&domain.CutoverReceipt{Command: activate, Ack: ack}, nil)
	if ready, err := store.SpaceReady(ctx, tenant); !ready || err != nil {
		t.Fatal(ready, err)
	}
	var n int
	err := db.QueryRow(ctx, `SELECT count(*) FROM knowledge_fs_workspace_cutover_ledgers l
 JOIN knowledge_fs_control_spaces c ON c.id=l.remote_freeze_control_space_id AND c.tenant_id=l.tenant_id
 WHERE l.tenant_id=$1 AND l.phase='cutover' AND l.cas_version=7 AND l.remote_activation_revision=7
 AND l.remote_freeze_revision=5 AND l.remote_activation_replayed AND l.remote_freeze_applied
 AND l.rollback_cutoff_at=l.cutover_at+interval '30 days' AND c.lifecycle_operation_id=c.id AND c.state='deleted'`, tenant).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	exec(`UPDATE knowledge_fs_workspace_cutover_ledgers SET rolled_back_at=now(),phase='rolled_back',product_routes_enabled=false WHERE tenant_id=$1`, tenant)
	blocked()
}

func TestEmptyWorkspaceTransitionRecovery(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	s := &repo.Store{Pool: db}
	tenant, owner := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'Legacy')`, tenant)
	pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status) VALUES($1,'owner','owner@example.org','active')`, owner)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')`, tenant, owner)
	freeze, err := s.NextCutover(ctx, tenant, nil)
	if err != nil || freeze == nil {
		t.Fatal(freeze, err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	r := domain.CutoverRequest{Tenant: tenant, Operation: domain.FreezeWorkspace, Version: 4, At: at}
	ack := domain.CutoverReceipt{Command: *freeze, Ack: domain.CutoverAck{Effective: at, Updated: at, Applied: true}}
	blocked := func(change *domain.CutoverReceipt) {
		t.Helper()
		if v, err := s.TransitionWorkspace(ctx, r, change); err == nil {
			t.Fatal("transition unexpectedly allowed", v)
		}
	}
	r.Version--
	blocked(nil)
	r.Version++
	r.At = at.Add(time.Hour)
	blocked(nil)
	r.At = at
	r.Operation = "other"
	blocked(nil)
	r.Operation = domain.FreezeWorkspace
	exec := func(sql string) { t.Helper(); pgtest.Exec(t, db, sql, tenant) }
	exec(`UPDATE knowledge_fs_workspace_cutover_ledgers SET shadow_producer='untrusted' WHERE tenant_id=$1`)
	blocked(nil)
	exec(`UPDATE knowledge_fs_workspace_cutover_ledgers SET shadow_producer='dify-shadow-authorizer' WHERE tenant_id=$1`)
	exec(`INSERT INTO knowledge_fs_migration_issues(tenant_id,ledger_id,issue_key,kind,details)
 SELECT tenant_id,id,'pending','migration','{}' FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1`)
	blocked(nil)
	exec(`UPDATE knowledge_fs_migration_issues SET status='resolved' WHERE tenant_id=$1`)
	// A delayed remote receipt cannot recreate a vanished audit anchor.
	exec(`DELETE FROM knowledge_fs_control_spaces WHERE tenant_id=$1`)
	blocked(&ack)
	exec(`UPDATE knowledge_fs_workspace_cutover_ledgers SET source_task_watermark=1 WHERE tenant_id=$1`)
	blocked(nil)
	exec(`UPDATE knowledge_fs_workspace_cutover_ledgers SET source_task_watermark=0 WHERE tenant_id=$1`)
	if again, err := s.TransitionWorkspace(ctx, r, nil); err != nil || again != *freeze {
		t.Fatal(again, err)
	}
	stale := ack
	stale.Command.Revision++
	blocked(&stale)
	stale.Command.Control = uuid.NewString()
	blocked(&stale)
	exec(`UPDATE knowledge_fs_control_spaces SET provisioning_key='unrelated' WHERE tenant_id=$1`)
	blocked(&ack)
	exec(`DELETE FROM knowledge_fs_control_spaces WHERE tenant_id=$1`)
	if again, err := s.TransitionWorkspace(ctx, r, nil); err != nil || again != *freeze {
		t.Fatal(again, err)
	}
	if _, err := s.TransitionWorkspace(ctx, r, &ack); err != nil {
		t.Fatal(err)
	}
	blocked(&ack)
}
