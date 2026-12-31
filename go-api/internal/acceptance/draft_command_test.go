package acceptance_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDraftCleanupCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, user, app, file, live := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	key := "upload_files/" + tenant + "/orphan.json"
	path := filepath.Join(d.dir, "storage", key)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("draft"), 0600); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES ($1,$2,'live','workflow',true,true)`, live, tenant)
	pgtest.Exec(t, db, `WITH u AS (
 INSERT INTO upload_files(tenant_id,storage_type,key,name,size,extension,created_by)
 VALUES ($1,'opendal',$2,'orphan.json',5,'json',$3) RETURNING id)
 INSERT INTO workflow_draft_variable_files(id,tenant_id,app_id,user_id,upload_file_id,size,value_type)
 SELECT $4,$1,$5,$3,id,5,'string' FROM u`, tenant, key, user, file, app)
	pgtest.Exec(t, db, `INSERT INTO workflow_draft_variables(app_id,user_id,node_id,name,description,selector,value_type,value,visible,editable,file_id)
 VALUES ($1,$2,'n','one','','[]','string','sensitive',true,true,$3),($1,$2,'n','two','','[]','string','sensitive',true,true,NULL),
 ($4,$2,'n','live','','[]','string','sensitive',true,true,NULL),(gen_random_uuid(),$2,'n','other','','[]','string','sensitive',true,true,NULL)`, app, user, file, live)
	check := func(want int, exists bool) {
		t.Helper()
		var n int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM workflow_draft_variables").Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
		if _, err := os.Stat(path); exists && err != nil || !exists && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(path, err)
		}
	}
	const name = "cleanup-orphaned-draft-variables"
	out := d.run("worker", name, "--dry-run")
	if !strings.Contains(out, `"variables":3`) || strings.Contains(out, "sensitive") {
		t.Fatal(out)
	}
	check(4, true)
	cmd := exec.CommandContext(t.Context(), filepath.Join(d.dir, "worker"), name)
	cmd.Dir, cmd.Env = d.dir, d.env
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "operation cancelled") {
		t.Fatal(string(out), err)
	}
	check(4, true)
	d.run("worker", name, "--force", "--max-apps", "1", "--batch-size", "1")
	check(2, false)
	d.run("worker", name, "-f")
	check(1, false)
	d.run("worker", name)
	check(1, false)
}
