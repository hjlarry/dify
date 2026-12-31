package retention_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
)

type draftObjects struct {
	fail  string
	calls map[string]int
	hook  func()
}

func (d *draftObjects) Kind() string { return "local" }
func (d *draftObjects) Remove(_ context.Context, key string) error {
	if d.hook != nil {
		d.hook()
	}
	d.calls[key]++
	if d.fail == key {
		return io.ErrUnexpectedEOF
	}
	return nil
}
func draftOrphan(t *testing.T, pool *pgxpool.Pool, tenant, app, user, file string) string {
	t.Helper()
	id, key := uuid.NewString(), "upload_files/"+tenant+"/"+file+".json"
	pgtest.Exec(t, pool, `INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by)
 VALUES($1,$2,'local',$3,'value.json',10,'json',$4)`, id, tenant, key, user)
	pgtest.Exec(t, pool, `INSERT INTO workflow_draft_variable_files(id,tenant_id,app_id,user_id,upload_file_id,size,value_type)
 VALUES($1,$2,$3,$4,$5,10,'string')`, file, tenant, app, user, id)
	orphanVar(t, pool, app, user, file)
	return key
}
func orphanVar(t *testing.T, pool *pgxpool.Pool, app, user string, file any) {
	t.Helper()
	pgtest.Exec(t, pool, `INSERT INTO workflow_draft_variables(app_id,user_id,node_id,name,description,selector,value_type,value,visible,editable,file_id)
 VALUES($1,$2,'node',gen_random_uuid()::text,'','[]','string','1',true,true,$3)`, app, user, file)
}

func TestOrphanDrafts(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	tenant, user, app, live, pending := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site)VALUES($1,$2,'Live','workflow',true,true)", live, tenant)
	pgtest.Exec(t, db, "INSERT INTO go_app_deletions(tenant_id,app_id) VALUES($1,$2)", tenant, pending)
	orphanVar(t, db, live, user, nil)
	orphanVar(t, db, pending, user, nil)
	orphanVar(t, db, app, user, nil)
	foreign := uuid.NewString()
	draftOrphan(t, db, tenant, live, user, foreign)
	orphanVar(t, db, app, user, foreign)
	failedFile := uuid.NewString()
	bad := draftOrphan(t, db, tenant, app, user, failedFile)
	good := draftOrphan(t, db, tenant, app, user, uuid.NewString())
	orphanVar(t, db, app, user, failedFile)
	objects := &draftObjects{fail: bad, calls: map[string]int{}}
	d := retention.Drafts{Pool: db, Objects: objects}
	stats, err := d.Orphans(ctx)
	if err != nil || len(stats) != 1 || stats[0].App != app || stats[0].Variables != 5 || stats[0].Files != 4 {
		t.Fatal(stats, err)
	}
	for _, id := range []string{live, pending} {
		if n, err := d.Clean(ctx, id, 1); err != nil || n.Variables != 0 {
			t.Fatal(n, err)
		}
	}
	n, err := d.Clean(ctx, app, 5)
	if !errors.Is(err, io.ErrUnexpectedEOF) || n.Variables != 3 || n.Files != 1 || len(objects.calls) != 2 || objects.calls[good] != 1 || objects.calls[bad] != 1 {
		t.Fatal(n, err, objects.calls)
	}
	stats, err = d.Orphans(ctx)
	if err != nil || len(stats) != 1 || stats[0].Variables != 2 || stats[0].Files != 2 {
		t.Fatal(stats, err)
	}
	objects.fail = ""
	if n, err = d.Clean(ctx, app, 1); err != nil || n.Variables != 2 || n.Files != 1 || objects.calls[bad] != 2 {
		t.Fatal(n, err, objects.calls)
	}
	var refs, files, uploads int
	if err = db.QueryRow(ctx, "SELECT (SELECT count(*) FROM workflow_draft_variables),(SELECT count(*) FROM workflow_draft_variable_files),(SELECT count(*) FROM upload_files)").Scan(&refs, &files, &uploads); err != nil || refs != 3 || files != 1 || uploads != 1 {
		t.Fatal(refs, files, uploads, err)
	}
}

func TestOrphanDraftsRecovery(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	tenant, app, user, file := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	key := draftOrphan(t, db, tenant, app, user, file)
	obj := &draftObjects{calls: map[string]int{}}
	d := retention.Drafts{Pool: db, Objects: obj}
	pgtest.Exec(t, db, "UPDATE upload_files SET storage_type='s3'")
	if n, err := d.Clean(ctx, app, 1); err == nil || n.Variables != 0 || len(obj.calls) != 0 {
		t.Fatal(n, err)
	}
	pgtest.Exec(t, db, "UPDATE upload_files SET storage_type='local'")
	obj.hook = func() {
		if db.Stat().AcquiredConns() != 0 {
			t.Fatal("database connection held through object storage I/O")
		}
		pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site)VALUES($1,$2,'Restored','workflow',true,true)`, app, tenant)
	}
	if n, err := d.Clean(ctx, app, 1); err == nil || n.Variables != 0 {
		t.Fatal(n, err)
	}
	obj.hook = nil
	pgtest.Exec(t, db, "DELETE FROM apps WHERE id=$1", app)
	pgtest.Exec(t, db, `CREATE FUNCTION fail_orphan() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'interrupted';END; $$ LANGUAGE plpgsql`)
	pgtest.Exec(t, db, "CREATE TRIGGER interrupt BEFORE DELETE ON upload_files FOR EACH ROW EXECUTE FUNCTION fail_orphan()")
	if n, err := d.Clean(ctx, app, 1); err == nil || n.Variables != 0 {
		t.Fatal(n, err)
	}
	pgtest.Exec(t, db, "DROP TRIGGER interrupt ON upload_files")
	if n, err := d.Clean(ctx, app, 1); err != nil || n.Variables != 1 || n.Files != 1 || obj.calls[key] != 3 {
		t.Fatal(n, err, obj.calls)
	}
}

func TestOrphanDraftsSharedUpload(t *testing.T) {
	db := pgtest.Open(t)
	tenant, app, user := uuid.NewString(), uuid.NewString(), uuid.NewString()
	key := draftOrphan(t, db, tenant, app, user, uuid.NewString())
	pgtest.Exec(t, db, `INSERT INTO upload_files(tenant_id,storage_type,key,name,size,extension,created_by)
 VALUES(gen_random_uuid(),'local',$1,'value.json',10,'json',$2)`, key, user)
	obj := &draftObjects{calls: map[string]int{}}
	d := retention.Drafts{Pool: db, Objects: obj}
	n, err := d.Clean(t.Context(), app, 1)
	if err != nil || n.Variables != 1 || n.Files != 0 || len(obj.calls) != 0 {
		t.Fatal(n, err)
	}
	var count int
	if err = db.QueryRow(t.Context(), "SELECT count(*) FROM upload_files").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}
