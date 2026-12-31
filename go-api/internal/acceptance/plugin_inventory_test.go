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
