package transport_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func rosterPayload(t *testing.T, f *fixture) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	file, err := z.Create("SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(file, "---\nname: local\ndescription: Portable skill\n---\nBody.\n"); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	for key, data := range map[string][]byte{"original/skill": b.Bytes(), "original/pdf": []byte("PDF"), "original/icon": []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"></svg>`)} {
		if err = f.store.Objects.Create(t.Context(), key, data); err != nil {
			t.Fatal(err)
		}
	}
	it, icon := "image", "old-icon"
	src := domain.AgentPackageSource{
		Metadata:        domain.AgentMetadata{Metadata: domain.Metadata{Name: "Portable", IconType: &it, Icon: &icon}},
		Soul:            `{"config_files":[{"name":"book.pdf","file_kind":"upload_file","file_id":"doc"}]}`,
		Uploads:         map[string]domain.AgentPackageFile{"doc": {Key: "original/pdf", MIME: "application/pdf"}, icon: {Key: "original/icon", Extension: "svg"}},
		WorkspaceSkills: []domain.PackageSkill{{Name: "local", Key: "original/skill"}},
	}
	assets := domain.AgentAssets{}
	p, err := src.Portable(&assets)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.CollectWorkspaceSkills(src.WorkspaceSkills, &assets); err != nil {
		t.Fatal(err)
	}
	header := map[string]any{"name": "Source", "mode": "agent", "icon_type": it, "icon": icon}
	if err = assets.CollectIcon(header, src.Uploads); err != nil {
		t.Fatal(err)
	}
	doc := domain.AgentDocument{Version: domain.DSLVersion, Kind: "app", App: header, Agent: domain.AgentPackageReference{PackageRef: "agent_1"}, Packages: map[string]domain.AgentPackage{"agent_1": p}, Dependencies: []map[string]any{}}
	var out bytes.Buffer
	if err = f.apps.PackageLimits.WriteAgentPackage(t.Context(), &out, doc, assets, f.store.Objects); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestAgentPackageImport(t *testing.T) {
	f := setup(t)
	data := rosterPayload(t, f)
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	result := f.uploadPackage(data, "ignored", 200)
	if result["status"] != "completed" || result["app_mode"] != "agent" || len(result["warnings"].([]any)) != 0 {
		t.Fatal(result)
	}
	app := result["app_id"].(string)
	agent, err := f.store.RosterAgentForApp(t.Context(), domain.Scope{Tenant: f.tenant, App: app})
	if err != nil {
		t.Fatal(err)
	}
	draft := f.call("GET", "/agent/"+agent+"/composer", "", 200)
	if draft["active_config_is_published"] != false {
		t.Fatal(draft)
	}
	code, b, err := f.send("GET", "/apps/"+app+"/export", "")
	if code != 200 || err != nil {
		t.Fatal(code, string(b), err)
	}
	doc, m := readExportedAgent(t, b)
	if doc.App["name"] != "Portable" || m["f_000001.pdf"] != "PDF" || !strings.Contains(m["i_000001.svg"], "<svg") || m["s_000001.zip"] == "" {
		t.Fatal(doc.App, len(m))
	}
	if !strings.Contains(m["app.yaml"], "Portable skill") || strings.Contains(m["app.yaml"], "old-icon") {
		t.Fatal(m["app.yaml"])
	}
	var broken bytes.Buffer
	z := zip.NewWriter(&broken)
	m["s_000001.zip"] = "broken"
	for name, value := range m {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(w, value); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	result = f.uploadPackage(broken.Bytes(), "", 200)
	if result["status"] != "completed-with-warnings" || result["warnings"].([]any)[0].(map[string]any)["code"] != "agent_skill_missing" {
		t.Fatal(result)
	}
	f.apps.PackageLimits.Bytes = 100
	if got := f.uploadPackage(data, "", 413); got["code"] != "roster_agent_package_too_large" {
		t.Fatal(got)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

type packagePermissions struct {
	creationAccess
	grant  map[string]bool
	checks []string
}

func (p *packagePermissions) CheckAccess(_ context.Context, _, _, scene, kind, id string) (bool, error) {
	p.checks = append(p.checks, scene)
	return kind == "" && id == "" && p.grant[scene], nil
}
func TestAgentPackageURLPermissions(t *testing.T) {
	f := setup(t)
	payload := string(rosterPayload(t, f))
	d := &importURL{content: payload}
	f.apps.Remote = d
	const fromURL = `{"mode":"yaml-url","yaml_url":"https://example.com/flow.yml","name":"ignored"}`
	const direct = `{"mode":"ifpkg-url","package_url":"https://example.com/flow.yml","name":"Renamed"}`
	const path = "/apps/imports"
	p := &packagePermissions{grant: map[string]bool{}}
	f.auth.Config.RBACEnabled = true
	f.auth.Enterprise = p
	f.call("POST", path, fromURL, 403)
	f.call("POST", path, direct, 403)
	if d.fetches != 0 {
		t.Fatal("network access before permission")
	}
	p.grant["agent_create"] = true
	f.uploadPackage([]byte(d.content), "", 403)
	p.grant["agent_import_export_dsl"] = true
	p.checks = nil
	result := f.call("POST", path, fromURL, 200)
	if result["status"] != "completed" || len(result["permission_keys"].([]any)) != 0 || !slices.Equal(p.checks, []string{"app_import_export_dsl", "agent_import_export_dsl", "agent_create", "agent_import_export_dsl"}) {
		t.Fatal(result, p.checks)
	}
	d.content = "version: 0.7.0"
	f.call("POST", path, fromURL, 403)
	f.call("POST", path, direct, 400)
	f.auth.Config.RBACEnabled = false
	d.content = payload
	result = f.call("POST", path, direct, 200)
	app := result["app_id"].(string)
	if r := f.call("GET", "/apps/"+app+"/export?format=yaml", "", 200); !strings.Contains(r["data"].(string), "Renamed") {
		t.Fatal(r)
	}
}
