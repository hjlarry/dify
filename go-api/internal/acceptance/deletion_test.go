package acceptance_test

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDeletionWorkerRestart(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	other, _ := d.publish(graphLLM)
	user, upload := uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	objects := blob.Local{Root: d.dir + "/storage"}
	put := func(key string) {
		t.Helper()
		if err := objects.Create(ctx, key, []byte("content")); err != nil {
			t.Fatal(err)
		}
	}
	key := "upload_files/" + d.Tenant + "/" + upload + ".txt"
	trace := "ops_trace/" + app
	keep := "ops_trace/" + other + "/keep.json"
	put(key)
	put(keep)
	// A non-directory at the trace prefix simulates an object listing failure.
	put(trace)
	exec(`INSERT INTO end_users(tenant_id,app_id,id,type,session_id) VALUES($1,$2,$3,'browser','session')`, d.Tenant, app, user)
	exec(`INSERT INTO end_users(tenant_id,app_id,type,session_id)
 SELECT $1,$2,'api',i::text FROM generate_series(1,500) i`, d.Tenant, app)
	exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by,created_by_role)
 VALUES($1,$2,'opendal',$3,'x',7,'txt',$4,'end_user')`, upload, d.Tenant, key, user)
	d.JSON("DELETE", "apps/"+app, nil, 204)
	check := func(q string) bool {
		t.Helper()
		var result bool
		if err := db.QueryRow(ctx, q, app).Scan(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if !check(`SELECT NOT EXISTS(SELECT 1 FROM apps WHERE id=$1) AND EXISTS(SELECT 1 FROM go_app_deletions WHERE app_id=$1)
 AND NOT EXISTS(SELECT 1 FROM api_tokens WHERE app_id=$1)`) {
		t.Fatal("deletion and access revocation must commit together")
	}
	stop := d.start("worker")
	d.await("cleanup retry", func() bool {
		return check(`SELECT EXISTS(SELECT 1 FROM go_app_deletions WHERE app_id=$1 AND lease IS NULL AND attempt>=1)`)
	})
	stop()
	if !check(`SELECT (SELECT count(*) FROM end_users WHERE app_id=$1)=501 AND EXISTS(SELECT 1 FROM workflows WHERE app_id=$1)`) {
		t.Fatal("lost cleanup evidence on storage failure")
	}
	if err := objects.Remove(ctx, trace); err != nil {
		t.Fatal(err)
	}
	for range 101 {
		put(trace + "/" + uuid.NewString() + ".json")
	}
	exec("UPDATE go_app_deletions SET available_at=now() WHERE app_id=$1", app)
	d.start("worker")
	d.await("durable application cleanup", func() bool {
		return check("SELECT NOT EXISTS(SELECT 1 FROM go_app_deletions WHERE app_id=$1)")
	})
	if check(`SELECT EXISTS(SELECT 1 FROM end_users WHERE app_id=$1) OR EXISTS(SELECT 1 FROM workflows WHERE app_id=$1)`) {
		t.Fatal("application data survived cleanup")
	}
	if err := objects.Visit(ctx, trace, func(names []string) error { t.Fatalf("remaining traces: %v", names); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, key, 10); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("upload survived", err)
	}
	if _, err := objects.Read(ctx, keep, 10); err != nil {
		t.Fatal(err)
	}
	d.JSON("GET", "apps/"+other, nil, 200)
}
