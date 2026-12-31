package acceptance_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOrphanRecordCommand(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, app := uuid.NewString(), uuid.NewString()
	root := d.dir + "/storage"
	objects := blob.Local{Root: root}
	names := []string{"free", "dangling", "kept", "past", "encoded", "offload", "job", "paused", "pending", "mirror"}
	ids := map[string]string{}
	key := func(name string) string { return "upload_files/" + tenant + "/" + name + ".txt" }
	for _, name := range names {
		ids[name] = d.legacyUpload(tenant, key(name))
		if err := objects.Create(ctx, key(name), []byte("abc")); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, a ...any) { t.Helper(); pgtest.Exec(t, db, q, a...) }
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'test','chat',true,true)`, app, tenant)
	exec(`INSERT INTO upload_files(tenant_id,storage_type,key,name,size,extension,created_by,created_by_role)
 SELECT $1,'local','batch/'||n||'.txt','test',0,'txt',gen_random_uuid(),'end_user' FROM generate_series(1,503) n`, uuid.NewString())
	exec(`INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source)
 SELECT $1,gen_random_uuid(),'{}','','[]',0,CASE WHEN n=300 THEN $2::text ELSE '' END,0,'USD','api' FROM generate_series(1,300) n`, app, ids["past"])
	ref := "dify-file-ref:" + base64.URLEncoding.EncodeToString([]byte(`{"record_id":"`+ids["encoded"]+`"}`))
	exec(`INSERT INTO conversations(app_id,mode,name,inputs,status,from_source,introduction)
 VALUES($1,'chat','test','{}','normal','api',$2)`, app, strings.Repeat(ref+" ", 4100))
	exec(`INSERT INTO message_files(message_id,type,transfer_method,created_by_role,created_by,upload_file_id)
 VALUES((SELECT id FROM messages LIMIT 1),'text','local_file','account',gen_random_uuid(),$1),
 (gen_random_uuid(),'text','local_file','account',gen_random_uuid(),$2)`, ids["kept"], ids["dangling"])
	exec(`INSERT INTO workflow_node_execution_offload(tenant_id,app_id,type,file_id) VALUES($1,$2,'outputs',$3)`, tenant, app, ids["offload"])
	exec(`INSERT INTO go_workflow_jobs(run_id,tenant_id,app_id,task_id,payload,state)
 VALUES(gen_random_uuid(),$1,$2,gen_random_uuid(),$3,'ready')`, tenant, app, []byte(ids["job"]))
	exec(`INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,kind,details)
 VALUES($1,gen_random_uuid(),'ingest',jsonb_build_object('file',$2::text))`, tenant, ids["pending"])
	exec(`INSERT INTO tool_files(user_id,tenant_id,file_key,mimetype,name,size) VALUES(gen_random_uuid(),$1,$2,'text/plain','tool',3)`, tenant, key("mirror"))
	run := uuid.NewString()
	exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
 VALUES($1,$2,$3,gen_random_uuid(),'workflow','debugging','1','paused','account',gen_random_uuid())`, run, tenant, app)
	exec(`INSERT INTO workflow_pauses(workflow_id,workflow_run_id,state_object_key) VALUES(gen_random_uuid(),$1,'pauses/opaque')`, run)
	const command = "clear-orphaned-file-records"
	check := func(files, links int) {
		t.Helper()
		var nf, nm, nt int
		err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM upload_files),(SELECT count(*) FROM message_files),(SELECT count(*) FROM tool_files)`).Scan(&nf, &nm, &nt)
		if err != nil || nf != files || nm != links || nt != 1 {
			t.Fatal(nf, nm, nt, err)
		}
	}
	out := d.run("worker", command, "--dry-run")
	if !strings.Contains(out, `"incomplete_scan":10`) || strings.Contains(out, ids["free"]) {
		t.Fatal("missing offload allowed removal")
	}
	if err := objects.Create(ctx, "pauses/opaque", []byte(ids["paused"])); err != nil {
		t.Fatal(err)
	}
	out = d.run("worker", command, "--dry-run")
	if !strings.Contains(out, `"upload_files":505`) || !strings.Contains(out, ids["free"]) || !strings.Contains(out, ids["dangling"]) {
		t.Fatal("incorrect preview")
	}
	check(513, 2)
	d.operatorCommand(false, "n\n", command)
	check(513, 2)
	out = d.run("worker", command, "--force")
	if !strings.Contains(out, `"message_files":1,"upload_files":505`) {
		t.Fatal("incorrect deletion count")
	}
	check(8, 1)
	d.run("worker", command, "-f")
	check(8, 1)
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(root, key(name)))
		if err != nil || string(data) != "abc" {
			t.Fatal("metadata cleanup changed object", name, err)
		}
		var found bool
		err = db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM upload_files WHERE id=$1)`, ids[name]).Scan(&found)
		if err != nil || found != (name != "free" && name != "dangling") {
			t.Fatal(name, found, err)
		}
	}
}
