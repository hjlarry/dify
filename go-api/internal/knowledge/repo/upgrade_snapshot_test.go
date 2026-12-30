package repo_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestUpgradeSnapshot(t *testing.T) {
	s, owner, member := spaceAdmin(t)
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, sql, args...) }
	ctx := t.Context()
	a := domain.Scope{Tenant: owner.Tenant, Account: owner.Account, Dataset: uuid.NewString(), Role: "owner"}
	other, app, file := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO datasets(id,tenant_id,name,created_by,maintainer,permission,retrieval_model) VALUES
 ($1,$2,'Dataset',$3,$3,'partial_members','{"top_k":11}'),($4,$2,'Other',$3,$3,'only_me','{}')`, a.Dataset, a.Tenant, a.Account, other)
	exec(`INSERT INTO dataset_permissions(tenant_id,dataset_id,account_id) VALUES($1,$2,$3),($1,$2,gen_random_uuid())`, a.Tenant, a.Dataset, member)
	exec(`INSERT INTO dataset_metadatas(tenant_id,dataset_id,name,type,created_by) VALUES($1,$2,'pages','number',$3)`, a.Tenant, a.Dataset, a.Account)
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'app','workflow',true,true)`, app, a.Tenant)
	exec(`INSERT INTO app_dataset_joins(app_id,dataset_id) VALUES($1,$2)`, app, a.Dataset)
	exec(`INSERT INTO documents(id,tenant_id,dataset_id,"position",data_source_type,data_source_info,batch,name,created_from,created_by,indexing_status,archived,doc_metadata)
 SELECT gen_random_uuid(),$1,$2,i,'upload_file',json_build_object('upload_file_id',$4::text)::text,
 'batch','file','upload_file',$3,'completed',i=2,'{"pages":9007199254740993}'::jsonb FROM generate_series(1,2) AS i`, a.Tenant, a.Dataset, a.Account, file)
	exec(`INSERT INTO documents(id,tenant_id,dataset_id,"position",data_source_type,data_source_info,batch,name,created_from,created_by)
 VALUES(gen_random_uuid(),$1,$2,3,'website_crawl','{"provider":"Web","url":"https://example.org"}','batch','web','upload_file',$3)`, a.Tenant, a.Dataset, a.Account)
	models := domain.UpgradeModels{Embedding: domain.UpgradeIntent{Plugin: "langgenius/demo", Provider: "demo", Model: "vector"}, Rerank: domain.UpgradeIntent{Plugin: "langgenius/demo", Provider: "demo", Model: "rank"}, Reasoning: domain.UpgradeIntent{Plugin: "langgenius/demo", Provider: "demo", Model: "chat"}}
	const key = "snapshot-test"
	exec(`ALTER TABLE knowledge_fs_upgrade_file_leases ADD CONSTRAINT reject_lease CHECK(false) NOT VALID`)
	if result, err := s.SnapshotUpgrade(ctx, a, key, models); err == nil || result != nil {
		t.Fatal("expected failure at last write")
	}
	exec(`ALTER TABLE knowledge_fs_upgrade_file_leases DROP CONSTRAINT reject_lease`)
	if result, err := s.ReplayUpgrade(ctx, a, key, nil); err != nil || result != nil {
		t.Fatal("partial snapshot", result, err)
	}
	jobs := make([]*domain.UpgradeJob, 16)
	var wg sync.WaitGroup
	for i := range jobs {
		wg.Go(func() {
			job, err := s.SnapshotUpgrade(ctx, a, key, models)
			if err != nil {
				t.Error(err)
				return
			}
			jobs[i] = job
		})
	}
	wg.Wait()
	for _, j := range jobs {
		if j == nil || j.ID != jobs[0].ID || j.TotalDocuments != 3 || j.TotalSources != 1 || j.Status != "queued" || j.Stage != "validating" {
			t.Fatal(j)
		}
	}
	id := jobs[0].ID
	exec(`UPDATE datasets SET name='Renamed', retrieval_model='{}' WHERE id=$1`, a.Dataset)
	exec(`DELETE FROM documents WHERE dataset_id=$1`, a.Dataset)
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_fs_upgrade_jobs j WHERE j.id=$1
 AND j.config_snapshot->>'name'='Dataset' AND j.config_snapshot->'metadata_fields'->0->>'name'='pages'
 AND j.resolved_configuration->'retrieval'->>'topK'='11'
 AND (j.permission_snapshot->'member_account_ids')::jsonb=jsonb_build_array($2::text)
 AND j.app_binding_snapshot->0->>'app_id'=$3 AND j.app_binding_snapshot->0->>'caller_kind'='workflow'
 AND (SELECT count(*) FROM knowledge_fs_upgrade_documents WHERE job_id=j.id AND metadata_snapshot->>'pages'='9007199254740993')=2
 AND EXISTS(SELECT 1 FROM knowledge_fs_upgrade_documents WHERE job_id=j.id AND NOT desired_enabled AND legacy_archived AND legacy_display_status='archived')
 AND EXISTS(SELECT 1 FROM knowledge_fs_upgrade_sources WHERE job_id=j.id AND payload_snapshot->>'kind'='website_crawl')
 AND (SELECT count(*) FROM knowledge_fs_upgrade_file_leases WHERE job_id=j.id AND status='active' AND expires_at=j.snapshot_at+interval '7 days')=1`, id, member, app).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal("immutable snapshot", n, err)
	}
	if replay, err := s.SnapshotUpgrade(ctx, a, "different-key", models); err != nil || replay.ID != id {
		t.Fatal(err, replay)
	}
	conflict := func(err error) {
		t.Helper()
		var e *identity.Rejection
		if !errors.As(err, &e) || e.Status != 409 {
			t.Fatal(err)
		}
	}
	models.Rerank.Model = "other"
	_, err = s.ReplayUpgrade(ctx, a, key, &models)
	conflict(err)
	_, err = s.SnapshotUpgrade(ctx, a, "different-key", models)
	conflict(err)
	exec(`UPDATE knowledge_fs_upgrade_jobs SET status='failed',attempt_count=11,completed_documents=1,stage='creating_sources' WHERE id=$1`, id)
	exec(`UPDATE knowledge_fs_upgrade_documents SET status=CASE WHEN legacy_archived THEN 'succeeded' ELSE 'failed' END WHERE job_id=$1`, id)
	exec(`UPDATE knowledge_fs_upgrade_sources SET status='failed',last_error_code='expired' WHERE job_id=$1`, id)
	exec(`UPDATE knowledge_fs_upgrade_file_leases SET expires_at=now()-interval '1 hour' WHERE job_id=$1`, id)
	if err = s.RetryUpgrade(ctx, a, id); err != nil {
		t.Fatal(err)
	}
	err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_fs_upgrade_jobs j WHERE j.id=$1 AND j.status='queued'
 AND stage='creating_sources' AND attempt_count=11 AND completed_documents=1
 AND (SELECT count(*) FROM knowledge_fs_upgrade_documents d WHERE d.job_id=j.id AND d.status='pending')=2
 AND EXISTS(SELECT 1 FROM knowledge_fs_upgrade_documents d WHERE d.job_id=j.id AND d.status='succeeded')
 AND EXISTS(SELECT 1 FROM knowledge_fs_upgrade_sources s WHERE s.job_id=j.id AND s.status='pending' AND s.last_error_code IS NULL)
 AND EXISTS(SELECT 1 FROM knowledge_fs_upgrade_file_leases l WHERE l.job_id=j.id AND l.expires_at>now()+interval '6 days')`, id).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal("retry failed to preserve completed work", n, err)
	}
	a.Dataset = other
	_, err = s.ReplayUpgrade(ctx, a, key, nil)
	conflict(err)
}
