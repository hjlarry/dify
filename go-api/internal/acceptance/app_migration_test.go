package acceptance_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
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

func (d *deployment) migrationTarget() string {
	d.T.Helper()
	target := uuid.NewString()
	keys := crypto.CredentialKeys{Root: d.dir + "/storage"}
	public, err := keys.Create(d.T.Context(), target, false)
	if err != nil {
		d.T.Fatal(err)
	}
	pgtest.Exec(d.T, d.Storage.PG, "INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'Destination',$2)", target, public)
	pgtest.Exec(d.T, d.Storage.PG, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", target, d.Account)
	return target
}

func (d *deployment) importMigration(p migration.Package, ok bool, args ...string) string {
	d.T.Helper()
	data, err := json.Marshal(p)
	path := filepath.Join(d.dir, "migration-import.json")
	if err != nil || os.WriteFile(path, data, 0600) != nil {
		d.T.Fatal("write package", err)
	}
	out := d.operatorCommand(ok, "", append([]string{"import-app-migration", "--input", path}, args...)...)
	if strings.Contains(out, migrationKey) {
		d.T.Fatal("printed credentials")
	}
	return out
}

func TestAppMigrationImport(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	sel, child, caller, tool := d.migrationSource()
	sel.Secrets, sel.Apps.All = true, true
	sel.Additional = migration.Tools{API: []string{"lookup"}}
	target := d.migrationTarget()
	p, _, _ := d.exportMigration(sel)
	p.Metadata.Target = map[string]string{"name": "Destination", "id": target}
	mcpID := uuid.NewString()
	p.MCP = []migration.Resource{{"id": mcpID, "name": "Documents", "server_identifier": "docs",
		"server_url": "https://invalid.example/" + migrationKey, "headers": object{"Token": migrationKey},
		"icon_type": "emoji", "icon": "D", "tools": []object{{"name": "read", "inputSchema": object{"type": "object"}}}}}
	p.Dependencies = []migration.Resource{{"kind": "mcp_tool", "provider_id": "docs"}, {"kind": "mcp_tool", "provider_id": "absent"}}
	d.importMigration(p, false, "--operator-email", "not-a-member@example.test")
	out := d.importMigration(p, true, "--id-strategy", "generate-new-id", "--create-app-api-token-on-import")
	for _, line := range []string{"workflow created: 2", "app api tokens: 2 created, 0 reused", "workflow_tool created: 1", "api_tool created: 1", "mcp_tool created: 1", "dependency available: 1", "dependency skipped: 1", "missing in target tenant"} {
		if !strings.Contains(out, line) {
			t.Fatalf("missing %q in %s", line, out)
		}
	}
	var newChild, newCaller, newTool, key string
	if err := db.QueryRow(ctx, `SELECT p.app_id::text,a.id::text,p.id::text,t.token
        FROM tool_workflow_providers p JOIN apps a ON a.tenant_id=p.tenant_id AND a.id<>p.app_id
        JOIN api_tokens t ON t.app_id=a.id AND t.tenant_id=a.tenant_id
        WHERE p.tenant_id=$1 AND a.workflow_id IS NULL AND p.name='pick'`, target).Scan(&newChild, &newCaller, &newTool, &key); err != nil {
		t.Fatal(err)
	}
	if child == newChild || caller == newCaller || tool == newTool || strings.Contains(out, key) {
		t.Fatal("IDs or token handling")
	}
	for source, dest := range map[string]string{child: newChild, caller: newCaller, tool: newTool} {
		if !strings.Contains(out, source+" -> "+dest) {
			t.Fatal("missing mapping", out)
		}
	}
	sel.Source = migration.Workspace{ID: target, Name: "Destination"}
	sel.Additional.MCP = []string{"docs"}
	copy, _, _ := d.exportMigration(sel)
	if len(copy.API) != 1 || len(copy.WorkflowTools) != 1 || len(copy.MCP) != 1 || copy.MCP[0]["id"] == mcpID ||
		copy.API[0]["credentials"].(object)["api_key_value"] != migrationKey || copy.MCP[0]["headers"].(object)["Token"] != migrationKey {
		t.Fatal("private declarations were not restored under destination keys")
	}
	copy.Metadata.Import.CreateToken = true
	d.importMigration(copy, false, "--target-tenant", target)
	skipped := d.importMigration(copy, true, "--target-tenant", target, "--conflict-strategy", "skip")
	if !strings.Contains(skipped, "workflow skipped: 2") || !strings.Contains(skipped, "workflow_tool skipped: 1") || strings.Contains(skipped, "app api tokens:") {
		t.Fatal(skipped)
	}
	updated := d.importMigration(copy, true, "--target-tenant", "Destination", "--conflict-strategy", "update")
	if !strings.Contains(updated, "workflow updated: 2") || !strings.Contains(updated, "mcp_tool updated: 1") || !strings.Contains(updated, "0 created, 2 reused") {
		t.Fatal(updated)
	}
	d.JSON("POST", "workspaces/switch", object{"tenant_id": target}, 200)
	d.JSON("POST", "apps/"+newCaller+"/workflows/publish", object{}, 200)
	stop()
	d.start("api")
	data := d.json(key, "POST", "/v1/workflows/run", object{"inputs": object{}, "response_mode": "blocking", "user": "migration"}, 200)["data"].(object)
	if data["status"] != "succeeded" || data["outputs"].(object)["choice"] != "blue" {
		t.Fatal("round trip failed", data["status"])
	}
}

func TestAppMigrationPartialCommit(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	sel, child, parent, tool := d.migrationSource()
	stop()
	target := d.migrationTarget()
	sel.Apps.All = true
	sel.Import.CreateToken = true
	p, _, _ := d.exportMigration(sel)
	newChild, newCaller, newTool := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, row := range p.Workflows {
		if row["id"] == child {
			row["id"] = newChild
		} else if row["id"] == parent {
			row["id"] = newCaller
			row["dsl"] = strings.ReplaceAll(row["dsl"].(string), tool, newTool)
		}
	}
	p.WorkflowTools[0]["app_id"] = newChild
	p.WorkflowTools[0]["id"] = newTool
	p.WorkflowTools = append(p.WorkflowTools, migration.Resource{"app_id": child, "id": tool, "name": "not-in-destination"})
	p.Metadata.Target = map[string]string{"id": target, "name": "Destination"}
	p.Workflows = append(p.Workflows, migration.Resource{"id": uuid.NewString(), "dsl": "version: 0.7.0\napp: {name: old, mode: completion}"})
	out := d.importMigration(p, false, "--no-create-app-api-token-on-import")
	if !strings.Contains(out, "prior resource commits are retained") || !strings.Contains(out, "workflow created: 2") ||
		!strings.Contains(out, "workflow_tool unresolved: 1") || !strings.Contains(out, "workflow_tool created: 1") {
		t.Fatal("missing partial results", out)
	}
	var ok bool
	if err := db.QueryRow(t.Context(), `SELECT
        (SELECT count(*) FROM apps WHERE tenant_id=$1 AND id IN ($2,$3))=2 AND
        EXISTS(SELECT 1 FROM tool_workflow_providers WHERE tenant_id=$1 AND app_id=$2 AND id=$4) AND
        NOT EXISTS(SELECT 1 FROM api_tokens WHERE tenant_id=$1 AND type='app') AND
        EXISTS(SELECT 1 FROM workflows WHERE tenant_id=$1 AND app_id=$3 AND version='draft' AND graph LIKE '%' || $4::uuid::text || '%')`,
		target, newChild, newCaller, newTool).Scan(&ok); err != nil || !ok {
		t.Fatal("preserved IDs or key override", ok, err)
	}
	p.Workflows = p.Workflows[:len(p.Workflows)-1]
	out = d.importMigration(p, true, "--conflict-strategy", "skip")
	if !strings.Contains(out, "workflow skipped: 2") || !strings.Contains(out, "workflow_tool skipped: 1") {
		t.Fatal("retry", out)
	}
}
