package transport_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

func TestAgentYAMLImport(t *testing.T) {
	f := setup(t)
	const definition = `version: 0.7.0
kind: app
app: {name: Demo, mode: agent, icon_type: emoji, icon: 🐱}
agent: {package_ref: a}
agent_packages:
  a:
    metadata: {name: Original, role: Writer}
    workspace_skills: [{name: unknown, priority: 1}]
    omitted_assets: [{kind: file, name: missing.txt}]
    soul:
      model: {model_provider: example, model: m, plugin_id: demo/example, credential_ref: {type: model, id: source-secret, provider: example}}
      config_files: [{name: missing.txt, file_kind: upload_file, file_id: '', is_missing: true}]
      knowledge:
        sets:
        - id: first
          name: Books
          datasets: [{id: previous, name: Lost}]
          query: {mode: user_query}
          retrieval: {mode: single}
site: {title: Site}
dependencies:
- type: marketplace
  value: {marketplace_plugin_unique_identifier: "owner/model:0.0.1@digest"}
`
	t.Run("enterprise import requires the creator's Agent permission", func(t *testing.T) {
		member := setup(t)
		p := &packagePermissions{grant: map[string]bool{}}
		member.auth.Config.RBACEnabled = true
		member.auth.Enterprise = p
		run := func() (domain.ImportResult, error) {
			return member.apps.ImportAsCreator(t.Context(), member.tenant, "owner@example.test", definition, "Import", "")
		}
		var denied *identity.Rejection
		if _, err := run(); !errors.As(err, &denied) || denied.Status != 403 || strings.Join(p.checks, ",") != "agent_import_export_dsl" {
			t.Fatal(err, p.checks)
		}
		p.grant["agent_import_export_dsl"] = true
		if result, err := run(); err != nil || result.AppID == nil || *result.Mode != "agent" {
			t.Fatal(err, result)
		}
	})
	got := f.importDSL(definition, "Override", "", 200)
	id := got["app_id"].(string)
	if got["status"] != "completed-with-warnings" || got["app_mode"] != "agent" || got["imported_dsl_version"] != "0.7.0" {
		t.Fatal(got)
	}
	warnings := got["warnings"].([]any)
	if len(warnings) != 3 {
		t.Fatal(warnings)
	}
	for i, name := range []string{"agent_file_omitted", "agent_knowledge_unresolved", "agent_workspace_skill_unresolved"} {
		if warnings[i].(map[string]any)["code"] != name {
			t.Fatal(warnings)
		}
	}
	agent, err := f.store.RosterAgentForApp(t.Context(), domain.Scope{Tenant: f.tenant, App: id})
	if err != nil {
		t.Fatal(err)
	}
	draft := f.call("GET", "/agent/"+agent+"/composer", "", 200)
	if draft["draft"] == nil || draft["active_config_is_published"] != false || draft["agent_soul"] == nil {
		t.Fatal(draft)
	}
	exported := f.call("GET", "/apps/"+id+"/export?format=yaml", "", 200)["data"].(string)
	var d domain.AgentDocument
	if err = dsl.Decode([]byte(exported), &d); err != nil || d.App["name"] != "Override" || d.Site["title"] != "Site" || strings.Contains(exported, "source-secret") || !strings.Contains(exported, "missing-dataset-") {
		t.Fatal(exported, err)
	}
	check := "/apps/imports/" + id + "/check-dependencies"
	if deps := f.call("GET", check, "", 200)["leaked_dependencies"].([]any); len(deps) != 1 {
		t.Fatal(deps)
	}
	f.importDSL(definition, "", id, 400)
	f.importDSL(strings.Replace(definition, "package_ref: a", "package_ref: absent", 1), "", "", 400)
	pending := f.importDSL(strings.Replace(definition, "0.7.0", "1.0.0", 1), "Later", "", 202)
	done := f.call("POST", "/apps/imports/"+pending["id"].(string)+"/confirm", "", 200)
	if done["status"] != "completed-with-warnings" || done["app_mode"] != "agent" || done["app_id"] == nil {
		t.Fatal(done)
	}
	access := &rosterAccess{denied: true}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	f.call("GET", check, "", 403)
	if access.scene != "agent_preview" || access.kind != "agent" || access.id != agent {
		t.Fatal(access)
	}
	f.importDSL(definition, "", "", 403)
	if access.scene != "app_import_export_dsl" || access.kind != "" {
		t.Fatal(access)
	}
}
