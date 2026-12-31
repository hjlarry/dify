package acceptance_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const migrationKey = "test-value-never-log"
const migrationSchema = `{"openapi":"3.1.0","info":{"description":"Search"},"servers":[{"url":"https://api.example.net"}],"paths":{"/lookup":{"get":{"operationId":"lookup","parameters":[{"name":"term","in":"query","schema":{"type":"string"}}]}}}}`

func (d *deployment) migrationSource() (sel migration.Selection, child, parent, tool string) {
	d.T.Helper()
	d.JSON("POST", current+"tool-provider/api/add", object{"provider": "lookup", "schema": migrationSchema, "schema_type": "openapi", "icon": object{"background": "#fff", "content": "A"}, "credentials": object{"auth_type": "api_key_header", "api_key_value": migrationKey}, "labels": []string{"search"}}, 200)
	child, _ = d.publish(childGraph)
	const base = current + "tool-provider/workflow/"
	d.JSON("POST", base+"create", object{"workflow_app_id": child, "name": "pick", "label": "Choose", "description": "Select one", "icon": object{"background": "#fff", "content": "A"},
		"parameters": []object{{"name": "left", "description": "First", "form": "llm"}, {"name": "right", "description": "Second", "form": "llm"}}, "labels": []string{"search"}}, 200)
	tool = d.JSON("GET", base+"get?workflow_app_id="+child, nil, 200)["workflow_tool_id"].(string)
	parent, _ = d.publish(fmt.Sprintf(`{"nodes":[{"id":"s","data":{"type":"start"}},
        {"id":"w","data":{"type":"tool","provider_type":"workflow","provider_id":%q,"provider_name":"pick","tool_name":"pick","tool_label":"Pick","tool_configurations":{},"tool_parameters":{"left":"blue","right":"amber"}}},
        {"id":"end","data":{"type":"end","outputs":[{"variable":"choice","value_type":"string","value_selector":["w","choice"]}]}}],
        "edges":[{"source":"s","target":"w"},{"source":"w","target":"end"}]}`, tool))
	sel = migration.Template()
	sel.Source.ID = d.Tenant
	if err := d.Storage.PG.QueryRow(d.T.Context(), "SELECT name FROM tenants WHERE id=$1", d.Tenant).Scan(&sel.Source.Name); err != nil {
		d.T.Fatal(err)
	}
	sel.Apps = migration.Apps{IDs: []string{parent}}
	sel.Additional = migration.Tools{API: []string{"lookup", "lookup", "missing"}, MCP: []string{"docs", "docs"}}
	return
}

func (d *deployment) exportMigration(sel migration.Selection) (migration.Package, string, string) {
	d.T.Helper()
	config := filepath.Join(d.dir, "migration-config.json")
	path := filepath.Join(d.dir, "migration-export.json")
	data, err := json.Marshal(sel)
	if err != nil || os.WriteFile(config, data, 0600) != nil {
		d.T.Fatal("write config", err)
	}
	output := d.run("worker", "export-app-migration", "--input", config, "--output", path, "--overwrite")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 || strings.Contains(output, migrationKey) {
		d.T.Fatal("insecure export", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		d.T.Fatal(err)
	}
	p, err := migration.ReadPackage(bytes.NewReader(raw))
	if err != nil || bytes.Contains(raw, []byte(migrationKey)) != sel.Secrets {
		d.T.Fatal("invalid package or credentials", err)
	}
	return p, path, output
}

func TestAppMigrationExport(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	sel, child, _, tool := d.migrationSource()
	stop()
	p, path, out := d.exportMigration(sel)
	if len(p.Workflows) != 1 || len(p.API) != 1 || len(p.WorkflowTools) != 1 || len(p.MCP) != 0 || len(p.Dependencies) != 2 ||
		p.WorkflowTools[0]["id"] != tool || p.WorkflowTools[0]["app_id"] != child || p.WorkflowTools[0]["tool"] != nil ||
		p.Dependencies[0]["provider_id"] != child || p.Dependencies[1]["provider_id"] != "docs" || p.API[0]["credentials"] != nil ||
		!strings.Contains(out, "api_tool unresolved: 1") || !strings.Contains(out, "dependency dependency-only: 2") {
		t.Fatal("redacted package", out)
	}
	blocked := d.operatorCommand(false, "", "export-app-migration", "--input", filepath.Join(d.dir, "migration-config.json"), "--output", path)
	if !strings.Contains(blocked, "already exists") {
		t.Fatal(blocked)
	}
	sel.Apps.All = true
	sel.Secrets = true
	p, _, out = d.exportMigration(sel)
	if len(p.Workflows) != 2 || len(p.WorkflowTools) != 1 || len(p.Dependencies) != 0 || !strings.Contains(out, "mcp_tool unresolved: 1") {
		t.Fatal("private package", out)
	}
	sel.References = false
	p, _, _ = d.exportMigration(sel)
	if len(p.WorkflowTools) != 0 || len(p.API) != 1 {
		t.Fatal("manual only")
	}
}

func TestAppMigrationWizard(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	_, _, _, tool := d.migrationSource()
	stop()
	path := filepath.Join(d.dir, "wizard.json")
	run := func(ok bool, answers ...string) string {
		t.Helper()
		out := d.operatorCommand(ok, strings.Join(answers, "\n")+"\n", "app-migration-wizard")
		if strings.Contains(out, migrationKey) {
			t.Fatal("printed credentials")
		}
		return out
	}
	run(false, "1", "0")
	run(false, "", "", "", "", "", "", "", "", path, "n")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("written before confirmation")
	}
	out := run(true, "", "all", "y", "yes", "1,1", "", "n", "y", "", "", path, "")
	if !strings.Contains(out, "[auto]") || !strings.Contains(out, "[manual]") || !strings.Contains(out, "Migration export summary") {
		t.Fatal(out)
	}
	read := func() migration.Package {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		p, err := migration.ReadPackage(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := read()
	if len(p.Workflows) != 2 || len(p.WorkflowTools) != 1 || len(p.API) != 1 || p.WorkflowTools[0]["id"] != tool || p.Metadata.Secrets || !p.Metadata.Import.CreateToken ||
		p.Workflows[0]["create_app_api_token_on_import"] != true || p.Metadata.Import.Conflict != "update" || p.Metadata.Import.IDStrategy != "preserve-id" {
		t.Fatal("wizard defaults")
	}
	run(false, "", "", "", "", "", "", "", "", path, "")
	run(true, "", "1", "n", "y", "all", "", "y", "n", "generate-new-id", "skip", path, "y", "y")
	p = read()
	if len(p.Workflows) != 1 || len(p.WorkflowTools) != 0 || !p.Metadata.Secrets || p.Metadata.Import.Conflict != "skip" || p.Metadata.Import.IDStrategy != "generate-new-id" || len(p.API) != 1 || p.API[0]["credentials"] == nil {
		t.Fatal("explicit wizard choices")
	}
}
