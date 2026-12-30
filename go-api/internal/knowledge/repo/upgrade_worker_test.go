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

func TestUpgradeSourceHandoff(t *testing.T) {
	s, owner, _ := spaceAdmin(t)
	ctx := t.Context()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, query, args...) }
	id, item, match, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO knowledge_fs_upgrade_jobs(id,tenant_id,old_dataset_id,requested_by_account_id,owner_account_id,
 idempotency_key,snapshot_at,config_snapshot,permission_snapshot,app_binding_snapshot,tag_ids_snapshot,
 stage,new_control_space_id,total_sources,total_documents,completed_documents)
 VALUES($1,$2,gen_random_uuid(),$3,$3,'source-job',now(),'{}','{}','[]','[]','creating_sources',$4,1,3,1)`, id, owner.Tenant, owner.Account, owner.Control)
	exec(`INSERT INTO knowledge_fs_upgrade_sources(id,job_id,tenant_id,source_key,payload_snapshot)
 VALUES($1,$2,$3,'notion','{"kind":"online_document","legacy_workspace_id":"team","legacy_credential_id":"missing"}')`, item, id, owner.Tenant)
	exec(`INSERT INTO knowledge_fs_upgrade_documents(id,job_id,tenant_id,old_document_id,source_key,name,data_source_type,
 data_source_info,metadata_snapshot,desired_enabled,legacy_archived,legacy_indexing_status,status)
 SELECT gen_random_uuid(),$1,$2,gen_random_uuid(),'notion','doc','notion_import','{}','{}',true,false,'completed',
 CASE WHEN i=1 THEN 'succeeded' ELSE 'pending' END FROM generate_series(1,3) i`, id, owner.Tenant)
	exec(`INSERT INTO datasource_providers(id,tenant_id,plugin_id,provider,name,auth_type,encrypted_credentials,is_default,expires_at,visibility) VALUES
 ($1,$3,'langgenius/notion_datasource','notion_datasource','match','oauth','{"workspace_id":"team"}',false,0,'all_team_members'),
 ($2,$3,'langgenius/notion_datasource','notion_datasource','other','oauth','{"workspace_id":"other"}',true,0,'all_team_members')`, match, other, owner.Tenant)
	claim := func() domain.UpgradeStep {
		t.Helper()
		j, err := s.ClaimUpgrade(ctx)
		if err != nil || j == nil {
			t.Fatal(err)
		}
		return *j
	}
	j := claim()
	if j.Item != item || j.Source["credential_id"] != match || len(j.Source) != 2 {
		t.Fatal(j)
	}
	if err := s.SettleUpgrade(ctx, j, domain.UpgradeFailure("temporarily unavailable")); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE knowledge_fs_upgrade_sources SET payload_snapshot=jsonb_set(payload_snapshot::jsonb,'{legacy_credential_id}',to_jsonb($1::text)) WHERE id=$2 AND status='failed'`, other, item)
	exec(`UPDATE knowledge_fs_upgrade_sources SET status='pending' WHERE id=$1`, item)
	exec(`UPDATE knowledge_fs_upgrade_jobs SET status='queued' WHERE id=$1`, id)
	j = claim()
	if j.Source["credential_id"] != other {
		t.Fatal(j.Source)
	}
	out := domain.UpgradeOutcome{Source: uuid.NewString(), Connection: uuid.NewString(), Warning: "SyncUnavailable"}
	exec(`ALTER TABLE knowledge_fs_upgrade_sources ADD CONSTRAINT block_finish CHECK (status<>'succeeded') NOT VALID`)
	if err := s.SettleUpgrade(ctx, j, out); err == nil {
		t.Fatal("lost item on failed write")
	}
	exec(`ALTER TABLE knowledge_fs_upgrade_sources DROP CONSTRAINT block_finish`)
	if err := s.SettleUpgrade(ctx, j, out); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleUpgrade(ctx, j, out); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal(err)
	}
	j = claim()
	if j.Item != "" || j.CompletedDocuments != 3 || j.CompletedSources != 1 {
		t.Fatal(j)
	}
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_fs_upgrade_sources WHERE id=$1 AND status='succeeded'
 AND new_source_id=$2 AND new_connection_id=$3 AND initial_sync_task_id IS NULL AND last_error_code='SyncUnavailable'`, item, out.Source, out.Connection).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestUpgradeDocumentHandoff(t *testing.T) {
	s, a, _ := spaceAdmin(t)
	ctx := t.Context()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, query, args...) }
	job, file := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO knowledge_fs_upgrade_jobs(id,tenant_id,old_dataset_id,requested_by_account_id,owner_account_id,
 idempotency_key,snapshot_at,config_snapshot,permission_snapshot,app_binding_snapshot,tag_ids_snapshot,stage,new_control_space_id,total_documents)
 VALUES($1,$2,gen_random_uuid(),$3,$3,'doc-job',now(),'{}','{}','[]','[]','submitting_documents',$4,2)`, job, a.Tenant, a.Account, a.Control)
	exec(`INSERT INTO knowledge_fs_upgrade_documents(id,job_id,tenant_id,old_document_id,old_upload_file_id,name,data_source_type,
 data_source_info,metadata_snapshot,desired_enabled,legacy_archived,legacy_indexing_status)
 SELECT gen_random_uuid(),$1,$2,gen_random_uuid(),$3,'file','upload_file','{}','{}',true,false,'completed' FROM generate_series(1,2)`, job, a.Tenant, file)
	exec(`INSERT INTO knowledge_fs_upgrade_file_leases(id,job_id,old_upload_file_id,expires_at)
 VALUES(gen_random_uuid(),$1,$2,now()+interval '7 days')`, job, file)
	var remote string
	if err := s.Pool.QueryRow(ctx, `SELECT knowledge_space_id::text FROM knowledge_fs_control_spaces WHERE id=$1`, a.Control).Scan(&remote); err != nil {
		t.Fatal(err)
	}
	claim := func() domain.UpgradeStep {
		t.Helper()
		j, err := s.ClaimUpgrade(ctx)
		if err != nil || j == nil {
			t.Fatal(err)
		}
		return *j
	}
	reclaim := func() domain.UpgradeStep {
		exec(`UPDATE knowledge_fs_upgrade_jobs SET updated_at=now()-interval '12 minutes' WHERE id=$1`, job)
		return claim()
	}
	for n := 0; n < 2; n++ {
		j := claim()
		if j.File != file || j.Staged != "" || int(j.CompletedDocuments) != n {
			t.Fatal(j)
		}
		stage := newStage(t, s, a)
		if err := s.RememberUpgradeStage(ctx, j, stage.ID); err != nil {
			t.Fatal(err)
		}
		resumed := reclaim()
		if resumed.Staged != stage.ID || resumed.Item != j.Item {
			t.Fatal(resumed)
		}
		if err := s.RememberUpgradeStage(ctx, j, uuid.NewString()); !errors.Is(err, domain.ErrLifecycleLease) {
			t.Fatal(err)
		}
		opened, err := s.BeginStageClaim(ctx, stage.StageKey, a.Control)
		if err != nil {
			t.Fatal(err)
		}
		prepared, err := s.PrepareStage(ctx, opened, remote, uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		done, err := s.FinishStage(ctx, prepared, uuid.NewString(), uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		newer := reclaim()
		after, err := s.BeginStageClaim(ctx, stage.StageKey, a.Control)
		if err != nil || newer.Staged != stage.ID || after != done || after.Status != "claimed" {
			t.Fatal(after, err)
		}
		out := domain.UpgradeOutcome{Asset: after.Asset, Compilation: after.Job, Document: uuid.NewString()}
		if err := s.SettleUpgrade(ctx, resumed, out); !errors.Is(err, domain.ErrLifecycleLease) {
			t.Fatal(err)
		}
		if err := s.SettleUpgrade(ctx, newer, out); err != nil {
			t.Fatal(err)
		}
		var released bool
		err = s.Pool.QueryRow(ctx, `SELECT released_at IS NOT NULL AND status='released' FROM knowledge_fs_upgrade_file_leases WHERE job_id=$1`, job).Scan(&released)
		if err != nil || released != (n == 1) {
			t.Fatal(n, err, released)
		}
	}
	if v := claim(); v.Item != "" || v.CompletedDocuments != 2 {
		t.Fatal(v)
	}
}
