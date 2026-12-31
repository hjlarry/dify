package acceptance_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLegacyMetadataCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, id, creator, newest, existing, doc := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	run := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	run(`INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$2,'main',$3)`, id, tenant, creator)
	run(`INSERT INTO datasets(tenant_id,name,created_by) SELECT $1,'batch '||i,$2 FROM generate_series(1,101) AS i`, tenant, creator)
	run(`INSERT INTO documents(tenant_id,dataset_id,position,data_source_type,batch,name,created_from,created_by,doc_metadata)
 SELECT tenant_id,id,1,'upload_file','b','test','api',created_by,'{"topic":"data"}' FROM datasets WHERE name LIKE 'batch %'`)
	run(`INSERT INTO documents(id,tenant_id,dataset_id,position,data_source_type,batch,name,created_from,created_by,doc_metadata,created_at)
 VALUES ($1,$2,$3,1,'upload_file','b','test','api',$4,'{"number":1,"tag":"old","source":"file_upload"}','2000-01-01'),
 (gen_random_uuid(),$2,$3,2,'upload_file','b','test','api',$5,
 '{"number":4,"tag":"new","nested":{"keys":[]},"empty":null,"document_name":"x","upload_date":2,"last_update_date":3,"uploader":"y"}','2001-01-01'),
 (gen_random_uuid(),$2,$3,3,'upload_file','b','test','api',$4,'null','2002-01-01'),
 (gen_random_uuid(),gen_random_uuid(),$3,4,'upload_file','b','other','api',$4,'{"foreign":"value"}','2003-01-01')`, doc, tenant, id, creator, newest)
	run(`INSERT INTO dataset_metadatas(id,tenant_id,dataset_id,type,name,created_by) VALUES ($1,$2,$3,'number','number',$4),
 (gen_random_uuid(),gen_random_uuid(),$3,'string','tag',$4)`, existing, tenant, id, creator)
	run(`INSERT INTO dataset_metadata_bindings(tenant_id,dataset_id,metadata_id,document_id,created_by) VALUES ($1,$2,$3,$4,$5)`, tenant, id, existing, doc, creator)
	const command = "old-metadata-migration"
	// Fail the second insert and ensure the field creation rolls back with it.
	run(`ALTER TABLE dataset_metadata_bindings ADD CONSTRAINT block_legacy_migration CHECK (created_by <> '` + newest + `')`)
	out := d.operatorCommand(false, "", command)
	if !strings.Contains(out, id) {
		t.Fatal(out)
	}
	check := func(expected int, q string, args ...any) {
		t.Helper()
		var n int
		if err := db.QueryRow(t.Context(), q, args...).Scan(&n); err != nil || n != expected {
			t.Fatal(n, expected, q, err)
		}
	}
	check(1, `SELECT count(*) FROM dataset_metadatas WHERE dataset_id=$1 AND tenant_id=$2`, id, tenant)
	run(`ALTER TABLE dataset_metadata_bindings DROP CONSTRAINT block_legacy_migration`)
	var procs []*exec.Cmd
	for range 2 {
		p := exec.CommandContext(t.Context(), filepath.Join(d.dir, "worker"), command)
		p.Dir, p.Env = d.dir, d.env
		if err := p.Start(); err != nil {
			t.Fatal(err)
		}
		procs = append(procs, p)
	}
	for _, p := range procs {
		if err := p.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	out = d.run("worker", command)
	if !strings.Contains(out, `"datasets":102`) || !strings.Contains(out, `"fields_added":0`) || !strings.Contains(out, `"bindings_added":0`) {
		t.Fatal(out)
	}
	check(105, `SELECT count(*) FROM dataset_metadatas WHERE tenant_id=$1`, tenant)
	check(107, `SELECT count(*) FROM dataset_metadata_bindings WHERE tenant_id=$1`, tenant)
	check(3, `SELECT count(*) FROM dataset_metadatas WHERE tenant_id=$1 AND dataset_id=$2 AND name IN ('tag','nested','empty') AND type='string' AND created_by=$3`, tenant, id, newest)
	check(1, `SELECT count(*) FROM dataset_metadatas WHERE id=$1 AND type='number' AND created_by=$2`, existing, creator)
	check(1, `SELECT count(*) FROM documents WHERE id=$1 AND doc_metadata='{"number":1,"tag":"old","source":"file_upload"}'`, doc)
	check(0, `SELECT count(*) FROM dataset_metadata_bindings b JOIN documents d ON d.id=b.document_id JOIN dataset_metadatas m ON m.id=b.metadata_id WHERE b.tenant_id<>m.tenant_id OR b.created_by<>d.created_by`)
}
