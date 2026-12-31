package acceptance_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestPluginInventoryCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	const a = "11111111-0000-4000-8000-000000000001"
	const b = "22222222-0000-4000-8000-000000000002"
	const command = "extract-plugins"
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name,created_at) VALUES($1,'A','2025-01-01'),($2,'B','2025-01-01')", a, b)
	pgtest.Exec(t, db, "INSERT INTO providers(tenant_id,provider_name) VALUES($1,'google'),($1,'acme/one/model')", a)
	root := t.TempDir()
	output := filepath.Join(root, "inventory.jsonl")
	old := `{ "tenant_id":"33333333-0000-4000-8000-000000000003", "plugins":[], "metadata":1 }`
	if err := os.WriteFile(output, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	d.operatorCommand(false, "", command, "--output_file", output, "--workers", "0")
	d.run("worker", command, "--output_file", output, "--workers", "2")
	expected := old + "\n" + `{"tenant_id":"11111111-0000-4000-8000-000000000001","plugins":["acme/one","langgenius/gemini"]}
{"tenant_id":"22222222-0000-4000-8000-000000000002","plugins":[]}
`
	check := func() {
		t.Helper()
		info, err := os.Stat(output)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal(err)
		}
		got, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(got, []byte(expected)) {
			t.Fatal(string(got), err)
		}
		if files, err := os.ReadDir(root); err != nil || len(files) != 1 {
			t.Fatal("left temporary output", err)
		}
	}
	check()
	pgtest.Exec(t, db, `INSERT INTO workflows(tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 VALUES($1,gen_random_uuid(),'workflow','draft','{broken','{}',gen_random_uuid(),now())`, b)
	if out := d.operatorCommand(false, "", command, "--output_file", output); !strings.Contains(out, b) {
		t.Fatal(out)
	}
	check()
}

func TestUniquePluginIdentifiers(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	dir := t.TempDir()
	input := filepath.Join(dir, "p.jsonl")
	output := filepath.Join(dir, "unique.json")
	const command = "extract-unique-identifiers"
	const content = `{"tenant_id":"11111111-1111-4000-8000-000000000000","plugins":["org/model","org/model","a/tool"]}`
	if err := os.WriteFile(input, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	d.operatorCommand(false, "", command, "--input_file", input, "--output_file", input)
	if got, err := os.ReadFile(input); err != nil || string(got) != content {
		t.Fatal("input changed", err)
	}
	out := d.run("worker", command, "--input_file", input, "--output_file", output)
	if !strings.Contains(out, `"marketplace_enabled":false`) {
		t.Fatal(out)
	}
	if err := os.WriteFile(input, []byte(content+"\n{}"), 0600); err != nil {
		t.Fatal(err)
	}
	d.operatorCommand(false, "", command, "--input_file", input, "--output_file", output)
	if got, err := os.ReadFile(output); err != nil || strings.TrimSpace(string(got)) != `{"plugins":{},"plugin_not_exist":["org/model","a/tool"]}` {
		t.Fatal(string(got), err)
	}
}

func TestInstallPluginsCommand(t *testing.T) {
	db := pgtest.Open(t)
	daemon := modelDaemon(t)
	d := isolated(t, db, daemon)
	input, output := filepath.Join(d.dir, "plugins.jsonl"), filepath.Join(d.dir, "installed_plugins.jsonl")
	const id = "11111111-0000-4000-8000-000000000001"
	const command = "install-plugins"
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(input, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const inventory = `{"tenant_id":"11111111-0000-4000-8000-000000000001","plugins":["acme/model","acme/model"]}
{"tenant_id":"11111111-0000-4000-8000-000000000001","plugins":["acme/tool","acme/model"]}`
	write(inventory)
	if out := d.operatorCommand(false, "", command); !strings.Contains(out, "marketplace disabled") {
		t.Fatal(out)
	}
	d.env = append(d.env, "MARKETPLACE_ENABLED=true", "MARKETPLACE_API_URL=http://127.0.0.1:1")
	if out := d.operatorCommand(false, "", command); !strings.Contains(out, "inventory workspaces") {
		t.Fatal(out)
	}
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'A')", id)
	d.operatorCommand(false, "", command, "--workers", "0")
	d.operatorCommand(false, "", command, "--input_file", input, "--output_file", input)
	write(inventory + "\n" + `{"tenant_id":"foreign","plugins":[]}`)
	d.operatorCommand(false, "", command)
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("published partial report", err)
	}
	write(inventory)
	d.run("worker", command, "--workers", "2", "--input_file", input, "--output_file", output)
	got, err := os.ReadFile(output)
	if err != nil || strings.TrimSpace(string(got)) != `{"not_installed":[{"tenant_id":"11111111-0000-4000-8000-000000000001","plugin_not_exist":["acme/model","acme/tool"]}],"plugin_install_failed":[]}` || len(daemon.Calls()) != 0 {
		t.Fatal(string(got), err, len(daemon.Calls()))
	}
}

func TestMigratePluginDataCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	pgtest.Exec(t, db, `INSERT INTO datasets(tenant_id,name,created_by,embedding_model_provider,retrieval_model)
 SELECT gen_random_uuid(),'migrate',gen_random_uuid(),'google',
 '{"reranking_model":{"reranking_provider_name":"google","other":"keep"},"large":9007199254740993}'::jsonb
 FROM generate_series(1,1001)`)
	pgtest.Exec(t, db, `INSERT INTO datasets(tenant_id,name,created_by,embedding_model_provider,retrieval_model,runtime_mode) VALUES
 (gen_random_uuid(),'qualified',gen_random_uuid(),'acme/plugins/retriever','{"reranking_model":{"reranking_provider_name":"old"}}','general'),
 (gen_random_uuid(),'rerank',gen_random_uuid(),'openai','{"reranking_model":{"reranking_provider_name":"org/name/p"}}','general'),
 (gen_random_uuid(),'unset',gen_random_uuid(),NULL,'{}','general'),
 (gen_random_uuid(),'external',gen_random_uuid(),'old','{}','knowledge_fs')`)
	const command = "migrate-data-for-plugin"
	if out := d.run("worker", command, "--dry-run"); !strings.Contains(out, `"changes":1002`) {
		t.Fatal(out)
	}
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM datasets WHERE embedding_model_provider='google'").Scan(&n); err != nil || n != 1001 {
		t.Fatal(n, err)
	}
	if out := d.run("worker", command); !strings.Contains(out, `"changes":1002`) {
		t.Fatal(out)
	}
	var ok bool
	if err := db.QueryRow(t.Context(), `SELECT count(*),bool_and((CASE name
 WHEN 'migrate' THEN embedding_model_provider='langgenius/gemini/google' AND retrieval_model='{"reranking_model":{"reranking_provider_name":"langgenius/gemini/google","other":"keep"},"large":9007199254740993}'::jsonb
 WHEN 'qualified' THEN embedding_model_provider='acme/plugins/retriever' AND retrieval_model#>>'{reranking_model,reranking_provider_name}'='old'
 WHEN 'rerank' THEN embedding_model_provider='langgenius/openai/openai' AND retrieval_model#>>'{reranking_model,reranking_provider_name}'='org/name/p'
 WHEN 'unset' THEN embedding_model_provider IS NULL
 WHEN 'external' THEN embedding_model_provider='old'
 ELSE false END) IS TRUE) FROM datasets`).Scan(&n, &ok); err != nil || n != 1005 || !ok {
		t.Fatal(n, ok, err)
	}
	if out := d.run("worker", command); !strings.Contains(out, `"changes":0`) {
		t.Fatal(out)
	}
}
