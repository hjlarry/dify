package repo_test

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/google/uuid"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type rejectRemoval struct{ blob.Store }

func (r rejectRemoval) Remove(context.Context, string) error { return fs.ErrPermission }

func TestDeletedAppUploads(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	objects := blob.Local{Root: t.TempDir()}
	store := &repo.Store{Pool: db, Objects: rejectRemoval{objects}}
	job := app.Deletion{Tenant: uuid.NewString(), App: uuid.NewString(), Lease: uuid.NewString()}
	user, other := uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	exec(`INSERT INTO go_app_deletions(tenant_id,app_id,lease,available_at) VALUES($1,$2,$3,now()+interval '1 minute')`, job.Tenant, job.App, job.Lease)
	exec(`INSERT INTO end_users(tenant_id,id,app_id,type,session_id) VALUES($1,$2,$3,'browser','a'),($1,$4,gen_random_uuid(),'browser','b')`, job.Tenant, user, job.App, other)
	prefix := "upload_files/" + job.Tenant + "/"
	file := func(u, role string) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by,created_by_role)
   VALUES($1,$2,'local',$3,'x',1,'txt',$4,$5)`, id, job.Tenant, prefix+id, u, role)
		if err := objects.Create(ctx, prefix+id, []byte("x")); err != nil {
			t.Fatal(err)
		}
		return id
	}
	remove, shared, account, foreign := file(user, "end_user"), file(user, "end-user"), file(user, "account"), file(other, "end_user")
	exec(`INSERT INTO tenants(id,name,custom_config) VALUES($1,'retained',jsonb_build_object('icon',$2::text))`, job.Tenant, shared)
	// A full first page is in a different storage backend. Keep it and advance.
	exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by,created_by_role)
 SELECT ('00000000-0000-0000-0000-'||lpad(i::text,12,'0'))::uuid,$1,'other','elsewhere/'||i,'z',1,'txt',$2,'end-user' FROM generate_series(1,100) i`, job.Tenant, user)
	if done, err := store.CleanDeletionUploads(ctx, job); err != nil || done {
		t.Fatal(done, err)
	}
	if done, err := store.CleanDeletionUploads(ctx, job); !errors.Is(err, fs.ErrPermission) || done {
		t.Fatal(done, err)
	}
	var pending []string
	var rows int
	err := db.QueryRow(ctx, `SELECT pending_uploads,(SELECT count(*) FROM upload_files WHERE tenant_id=$1) FROM go_app_deletions WHERE tenant_id=$1`, job.Tenant).Scan(&pending, &rows)
	if err != nil || rows != 103 || len(pending) != 1 || pending[0] != prefix+remove {
		t.Fatal(rows, pending, err)
	}
	next := job
	next.Lease = uuid.NewString()
	exec(`UPDATE go_app_deletions SET lease=$1`, next.Lease)
	store = &repo.Store{Pool: db, Objects: objects}
	if _, err := store.CleanDeletionUploads(ctx, job); !errors.Is(err, app.ErrDeletionExpired) {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, prefix+remove, 2); err != nil {
		t.Fatal(err)
	}
	if done, err := store.CleanDeletionUploads(ctx, next); err != nil || done {
		t.Fatal(done, err)
	}
	if done, err := store.CleanDeletionUploads(ctx, next); err != nil || !done {
		t.Fatal(done, err)
	}
	if _, err := objects.Read(ctx, prefix+remove, 2); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, id := range []string{shared, account, foreign} {
		if _, err := objects.Read(ctx, prefix+id, 2); err != nil {
			t.Fatal(id, err)
		}
	}
}
