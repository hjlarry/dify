package acceptance_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/migrations"
)

func legacy(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	data, err := os.ReadFile("../../migrations/1.21.1.ddl")
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, `DO $ext$ BEGIN
 IF to_regprocedure('public.uuid_generate_v4()') IS NULL THEN CREATE EXTENSION "uuid-ossp"; END IF;
 END $ext$`)
	pgtest.Exec(t, db, string(data))
}

func TestFreshStartAndUpgrade(t *testing.T) {
	ctx := t.Context()
	t.Run("empty", func(t *testing.T) {
		db := pgtest.Empty(t)
		if err := migrations.Apply(ctx, db, migrations.Check); err == nil {
			t.Fatal("missing version passed")
		}
		if err := migrations.Apply(ctx, db, migrations.Upgrade); err == nil {
			t.Fatal("implicitly installed")
		}
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- migrations.Apply(ctx, db, migrations.Install) }()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		if err := migrations.Apply(ctx, db, migrations.Check); err != nil {
			t.Fatal(err)
		}
		var setups int
		if err := db.QueryRow(ctx, "select count(*) from dify_setups").Scan(&setups); err != nil || setups != 0 {
			t.Fatal(setups, err)
		}
		checkQueries(t, db)
		pgtest.Exec(t, db, "UPDATE go_schema_migrations SET checksum='invalid' WHERE name=(SELECT min(name) FROM go_schema_migrations)")
		if err := migrations.Apply(ctx, db, migrations.Upgrade); err == nil {
			t.Fatal("accepted altered history")
		}
	})
	t.Run("upgrade", func(t *testing.T) {
		db := pgtest.Empty(t)
		legacy(t, db)
		pgtest.Exec(t, db, `INSERT INTO dify_setups(version) VALUES ('1.21.1');
 DO $seed$ DECLARE tenant uuid:=gen_random_uuid(); actor uuid:=gen_random_uuid();
 a uuid:=gen_random_uuid(); ds uuid:=gen_random_uuid(); k uuid:=gen_random_uuid(); BEGIN
 INSERT INTO tenants(id,name) VALUES(tenant,'Original');
 INSERT INTO accounts(id,name,email) VALUES(actor,'Owner','owner@example.test');
 INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES(tenant,actor,'owner');
 INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES(a,tenant,'Chat','chat',true,true);
 INSERT INTO api_tokens(tenant_id,app_id,type,token) VALUES(tenant,a,'app','app-before-cutover');
 INSERT INTO provider_credentials(id,tenant_id,provider_name,credential_name,encrypted_config) VALUES(k,tenant,'openai','personal','unchanged');
 INSERT INTO providers(tenant_id,provider_name,credential_id,is_valid) VALUES(tenant,'openai',k,true);
 INSERT INTO datasets(id,tenant_id,name,created_by,provider) VALUES(ds,tenant,'Existing',actor,'vendor');
 INSERT INTO documents(tenant_id,dataset_id,position,data_source_type,batch,name,created_from,created_by,indexing_status)
 VALUES(tenant,ds,1,'upload_file','batch','notes','web',actor,'indexing');
 END $seed$;`)
		if err := migrations.Apply(ctx, db, migrations.Install); err == nil {
			t.Fatal("upgrade needs explicit cutover")
		}
		d := isolated(t, db, modelDaemon(t))
		pgtest.Exec(t, db, "UPDATE alembic_version SET version_num='unrelated'")
		d.operatorCommand(false, "", "upgrade-db")
		if err := migrations.Apply(ctx, db, migrations.Upgrade); err == nil {
			t.Fatal("unchecked baseline")
		}
		pgtest.Exec(t, db, "UPDATE alembic_version SET version_num='2c85aed4013a'")
		// Simulate a failure after adoption and verify the entire change rolls back.
		pgtest.Exec(t, db, "CREATE TABLE go_workflow_jobs(x int)")
		if err := migrations.Apply(ctx, db, migrations.Upgrade); err == nil {
			t.Fatal("accepted conflicting table")
		}
		var ok bool
		if err := db.QueryRow(ctx, `SELECT indexing_status='indexing' AND to_regclass('go_knowledge_jobs') IS NULL
 AND to_regclass('go_schema_migrations') IS NULL FROM documents`).Scan(&ok); err != nil || !ok {
			t.Fatal(err, ok)
		}
		pgtest.Exec(t, db, "DROP TABLE go_workflow_jobs")
		d.operatorCommand(false, "", "upgrade-db", "unexpected")
		d.operatorCommand(true, "", "upgrade-db")
		for _, mode := range []string{migrations.Upgrade, migrations.Check} {
			if err := migrations.Apply(ctx, db, mode); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.QueryRow(ctx, `SELECT count(*)=1 FROM documents d
 JOIN go_knowledge_jobs j ON j.document_id=d.id AND j.tenant_id=d.tenant_id AND j.dataset_id=d.dataset_id
 JOIN apps a ON a.tenant_id=d.tenant_id JOIN api_tokens k ON k.app_id=a.id AND k.tenant_id=a.tenant_id
 JOIN providers p ON p.tenant_id=a.tenant_id JOIN provider_credentials c ON c.id=p.credential_id AND c.tenant_id=p.tenant_id
 WHERE d.indexing_status='waiting' AND j.kind='ingest' AND j.details->>'actor'=d.created_by::text
 AND k.token='app-before-cutover' AND a.mode='chat' AND c.encrypted_config='unchanged'`).Scan(&ok); err != nil || !ok {
			t.Fatal(err, ok)
		}
	})
	t.Run("foreign database", func(t *testing.T) {
		db := pgtest.Empty(t)
		pgtest.Exec(t, db, "CREATE TABLE other(id int)")
		if err := migrations.Apply(ctx, db, migrations.Install); err == nil {
			t.Fatal("installed alongside unrelated data")
		}
	})
}

// Compile the actual generated statements against the release DDL. The
// narrower schema used by sqlc alone cannot catch missing production columns.
func checkQueries(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	files, err := filepath.Glob("../repo/sqlc/*.sql.go")
	if err != nil || len(files) == 0 {
		t.Fatal("missing generated queries", err)
	}
	re := regexp.MustCompile("(?s)const \\w+ = `-- name: (\\w+)[^\\n]*\\n([^`]+)`")
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			queries := re.FindAllSubmatch(data, -1)
			if len(queries) == 0 || len(queries) != bytes.Count(data, []byte("-- name: ")) {
				return fmt.Errorf("unrecognized generated statements in %s", file)
			}
			for _, q := range queries {
				if string(q[1]) == "LockSetup" {
					_, err = tx.Exec(ctx, string(q[2]))
				} else {
					_, err = tx.Prepare(ctx, string(q[1]), string(q[2]))
				}
				if err != nil {
					return fmt.Errorf("%s: %w", q[1], err)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func classicAgentTables(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	script, err := os.ReadFile("../../migrations/024_external_agents.sql")
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, string(script))
}

// spec: workspace-engine-selection/switching-does-not-restart-work
func TestCoexistenceManualSchemaPin(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Empty(t)
	legacy(t, db)
	sql, err := os.ReadFile("../../migrations/coexist_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	check := func(mode string, wantOK bool) {
		t.Helper()
		err := migrations.Apply(ctx, db, mode)
		if (err == nil) != wantOK {
			t.Fatalf("%s: want success %t, got %v", mode, wantOK, err)
		}
	}
	pin := func() {
		t.Helper()
		var digest string
		if err := db.QueryRow(ctx, string(sql)).Scan(&digest); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GO_COEXIST_SCHEMA_SHA256", digest)
	}
	pgtest.Exec(t, db, "UPDATE alembic_version SET version_num='manual'")
	t.Setenv("GO_COEXIST_SCHEMA_SHA256", "")
	check(migrations.Coexist, false)
	pin()
	check(migrations.Coexist, false) // The standalone schema cannot serve Python.
	pgtest.Exec(t, db, "CREATE TABLE human_input_contact_identities(id uuid PRIMARY KEY)")
	check(migrations.Coexist, false)
	pin()
	check(migrations.Coexist, false) // The pinned schema still lacks external agent tables.
	classicAgentTables(t, db)
	pin()
	check(migrations.Upgrade, false)
	check(migrations.CheckCoexist, false) // A matching base does not replace the ledger.
	check(migrations.Coexist, true)
	check(migrations.CheckCoexist, true)
	check(migrations.Coexist, true)
	pgtest.Exec(t, db, "UPDATE alembic_version SET version_num='2c85aed4013a'")
	check(migrations.CheckCoexist, false)
	pgtest.Exec(t, db, "UPDATE alembic_version SET version_num='manual'; ALTER TABLE apps ADD COLUMN schema_change boolean")
	check(migrations.CheckCoexist, false)
	pgtest.Exec(t, db, "ALTER TABLE apps DROP COLUMN schema_change; UPDATE go_schema_migrations SET checksum='invalid'")
	check(migrations.CheckCoexist, false)
}

func TestCoexistenceDefersDocumentAdoption(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Empty(t)
	legacy(t, db)
	pgtest.Exec(t, db, `DO $seed$ DECLARE tenant uuid:=gen_random_uuid(); actor uuid:=gen_random_uuid(); ds uuid:=gen_random_uuid(); BEGIN
 INSERT INTO datasets(id,tenant_id,name,created_by,provider) VALUES(ds,tenant,'Existing',actor,'vendor');
 INSERT INTO documents(tenant_id,dataset_id,position,data_source_type,batch,name,created_from,created_by,indexing_status)
 VALUES(tenant,ds,1,'upload_file','batch','in flight','web',actor,'indexing');
 END $seed$;`)
	apply := func(mode string, dual, pass bool) {
		t.Helper()
		err := migrations.Apply(ctx, db, migrations.ForDeployment(mode, dual))
		if (err == nil) != pass {
			t.Fatalf("%s dual=%t: %v", mode, dual, err)
		}
	}
	// The reduced Go installation has the same version, but lacks the
	// account contact table required by the original setup transaction.
	apply(migrations.Upgrade, true, false)
	pgtest.Exec(t, db, "CREATE TABLE human_input_contact_identities(id uuid PRIMARY KEY)")
	classicAgentTables(t, db)
	apply(migrations.Check, true, false)
	apply(migrations.Upgrade, true, true)
	apply(migrations.Coexist, true, true)
	apply(migrations.Check, true, true)
	apply(migrations.Check, false, false)
	apply(migrations.Install, false, false)
	var ok bool
	if err := db.QueryRow(ctx, `SELECT indexing_status='indexing' AND NOT EXISTS(SELECT FROM go_knowledge_jobs)
 AND EXISTS(SELECT FROM go_schema_migrations WHERE name='002_resume_knowledge.sql.deferred')
 AND to_regclass('go_tenant_engine_preferences') IS NOT NULL FROM documents`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
	// New work that arrived during coexistence is considered at cutover too.
	pgtest.Exec(t, db, `INSERT INTO documents(tenant_id,dataset_id,position,data_source_type,batch,name,created_from,created_by,indexing_status)
 SELECT tenant_id,dataset_id,2,data_source_type,batch,'second',created_from,created_by,'waiting' FROM documents`)
	apply(migrations.Upgrade, false, true)
	apply(migrations.Coexist, false, true)
	apply(migrations.Check, false, true)
	if err := db.QueryRow(ctx, `SELECT count(*)=2 AND count(DISTINCT document_id)=2 AND bool_and(indexing_status='waiting')
 FROM go_knowledge_jobs j JOIN documents d ON d.id=j.document_id`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
	pgtest.Exec(t, db, "UPDATE go_schema_migrations SET checksum='invalid' WHERE name='002_resume_knowledge.sql'")
	apply(migrations.Check, true, false)
	apply(migrations.Coexist, false, false)
}
