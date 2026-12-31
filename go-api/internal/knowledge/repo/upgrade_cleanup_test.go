package repo_test

import (
	"context"
	"errors"
	"io/fs"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDeferredUpgradeCleanup(t *testing.T) {
	s, a, _ := spaceAdmin(t)
	ctx := t.Context()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, query, args...) }
	local := blob.Local{Root: t.TempDir()}
	s.Objects = local
	service := usecase.Service{Store: s, Files: usecase.Files{Store: s, Objects: local}}
	ds := uuid.NewString()
	exec(`INSERT INTO datasets(id,tenant_id,name,created_by)VALUES($1,$2,'files',$3)`, ds, a.Tenant, a.Account)
	add := func() domain.Upload {
		id := uuid.NewString()
		f, err := s.InsertUpload(ctx, "", domain.Upload{ID: id, Tenant: a.Tenant, Role: "account", Actor: a.Account, Name: "file.md", Media: "text/markdown", Size: 4, Storage: local.Kind(), Key: "upload_files/" + a.Tenant + "/" + id + ".md", Extension: "md"})
		if err != nil {
			t.Fatal(err)
		}
		if err = local.Create(ctx, f.Key, []byte("text")); err != nil {
			t.Fatal(err)
		}
		return f
	}
	shared, referenced, expired := add(), add(), add()
	exec(`INSERT INTO documents(id,tenant_id,dataset_id,"position",data_source_type,data_source_info,batch,name,created_from,created_by)
 VALUES(gen_random_uuid(),$1,$2,1,'upload_file',json_build_object('upload_file_id',$4::text)::text,'b','kept','upload_file',$3)`, a.Tenant, ds, a.Account, referenced.ID)
	protect := func(files ...domain.Upload) string {
		id := uuid.NewString()
		exec(`INSERT INTO knowledge_fs_upgrade_jobs(id,tenant_id,old_dataset_id,requested_by_account_id,owner_account_id,
  idempotency_key,status,snapshot_at,config_snapshot,permission_snapshot,app_binding_snapshot,tag_ids_snapshot)
  VALUES($1::text::uuid,$2,$3,$4,$4,$1::text,'failed',now(),'{}','{}','[]','[]')`, id, a.Tenant, ds, a.Account)
		for _, f := range files {
			exec(`INSERT INTO knowledge_fs_upgrade_file_leases(id,job_id,old_upload_file_id,expires_at)
  VALUES(gen_random_uuid(),$1,$2,now()+interval '1 day')`, id, f.ID)
		}
		return id
	}
	first := protect(shared, referenced, expired)
	other := protect(shared)
	exec(`INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,kind,details)
 VALUES($1,$2,'files',jsonb_build_object('files',jsonb_build_array($3::text,$4::text,$5::text)))`, a.Tenant, ds, shared.ID, referenced.ID, expired.ID)
	consume := func(want int) {
		t.Helper()
		n := 0
		for {
			j, ok, err := s.Claim(ctx, []string{"files"}, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				break
			}
			n++
			if err = service.CleanFiles(ctx, j); err != nil {
				t.Fatal(err)
			}
		}
		if n != want {
			t.Fatal("jobs", n, want)
		}
	}
	check := func(f domain.Upload, want bool) {
		t.Helper()
		_, err := s.Upload(ctx, a.Tenant, f.ID)
		_, obj := local.Read(ctx, f.Key, f.Size)
		if (err == nil) != want || (obj == nil) != want || !want && !errors.Is(obj, fs.ErrNotExist) {
			t.Fatal(f.ID, want, err, obj)
		}
	}
	sweep := func(ctx context.Context) {
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if err := s.QueueDeferredUpgradeCleanup(ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
	consume(1)
	sweep(ctx)
	consume(0)
	check(shared, true)
	check(expired, true)
	exec(`UPDATE knowledge_fs_upgrade_file_leases SET expires_at=now()-interval '1 second' WHERE job_id=$1`, first)
	sweep(ctx)
	consume(1)
	check(shared, true)
	check(referenced, true)
	check(expired, false)
	exec(`UPDATE knowledge_fs_upgrade_file_leases SET status='released',released_at=now() WHERE job_id=$1`, other)
	sweep(ctx)
	consume(1)
	check(shared, false)
	check(referenced, true)
	sweep(ctx)
	consume(0)
}

func TestDeferredCleanupBatchesDistinctUploads(t *testing.T) {
	store, owner, _ := spaceAdmin(t)
	ctx := t.Context()
	file := uuid.NewString()
	pgtest.Exec(t, store.Pool, `WITH jobs AS (
        INSERT INTO knowledge_fs_upgrade_jobs(id,tenant_id,old_dataset_id,requested_by_account_id,owner_account_id,
          idempotency_key,status,snapshot_at,config_snapshot,permission_snapshot,app_binding_snapshot,tag_ids_snapshot)
        SELECT gen_random_uuid(),$1,gen_random_uuid(),$2,$2,gen_random_uuid()::text,'failed',now(),'{}','{}','[]','[]'
        FROM generate_series(1,101) RETURNING id)
        INSERT INTO knowledge_fs_upgrade_file_leases(id,job_id,old_upload_file_id,expires_at,cleanup_requested_at)
        SELECT gen_random_uuid(),id,$3,now()-interval '1 hour',now() FROM jobs`, owner.Tenant, owner.Account, file)
	for range 2 {
		if err := store.QueueDeferredUpgradeCleanup(ctx); err != nil {
			t.Fatal(err)
		}
		var jobs, expired int
		if err := store.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM go_knowledge_jobs
            WHERE tenant_id=$1 AND kind='files' AND details->'files'=jsonb_build_array($2::text)),
            (SELECT count(*) FROM knowledge_fs_upgrade_file_leases WHERE status='expired' AND cleanup_requested_at IS NULL)`, owner.Tenant, file).Scan(&jobs, &expired); err != nil || jobs != 1 || expired != 101 {
			t.Fatal(jobs, expired, err)
		}
	}
}
