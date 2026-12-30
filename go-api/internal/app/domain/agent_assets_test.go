package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentPackageAssets(t *testing.T) {
	it, icon := "image", "local-icon"
	src := AgentPackageSource{
		Metadata:        AgentMetadata{Metadata: Metadata{Name: "Example", Icon: &icon, IconType: &it}},
		Soul:            `{"config_skills":[{"name":"configured","file_id":"local-zip"},{"name":"absent","file_id":null,"is_missing":true}],"config_files":[{"file_kind":"upload_file","file_id":"local-upload","name":"Demo.DOCX"},{"file_kind":"tool_file","file_id":"local-tool","name":".config","mime_type":"text/x-config"}]}`,
		ToolFiles:       map[string]AgentPackageFile{"local-tool": {Key: "secret/one"}, "local-zip": {Key: "secret/two"}},
		Uploads:         map[string]AgentPackageFile{"local-upload": {Key: "secret/three", MIME: "text/plain"}, "local-icon": {Key: "secret/four", Extension: "PNG"}},
		WorkspaceSkills: []PackageSkill{{Name: "configured", Priority: 0, Key: "secret/a"}, {Name: "other", Description: "help", Priority: 2, Key: "secret/b"}, {Name: "absent", Priority: 1, Key: "secret/c"}},
	}
	var a AgentAssets
	p, err := src.Portable(&a)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.CollectWorkspaceSkills(src.WorkspaceSkills, &a); err != nil {
		t.Fatal(err)
	}
	if len(a.Skills) != 3 || a.Skills[0].Path != "s_000001.zip" || a.Skills[0].Name != "configured" || a.Skills[0].Scope != "agent_config" || a.Skills[1].Scope != "workspace" || a.Skills[1].Name != "absent" || a.Skills[2].Name != "other" {
		t.Fatal("skill shadowing", a.Skills)
	}
	if len(a.Files) != 2 || a.Files[0].Path != "f_000001.docx" || a.Files[1].Path != "f_000002.bin" || len(p.Omitted) != 1 || p.Omitted[0]["name"] != "absent" {
		t.Fatal(a.Files, p.Omitted)
	}
	files := entries(p.Soul["config_files"])
	if obj(files[0])["mime_type"] != "text/plain" || obj(files[1])["mime_type"] != "text/x-config" {
		t.Fatal(files)
	}
	if len(a.Icons) != 1 || a.Icons[0].Path != "i_000001.png" || p.Metadata["icon"] != a.Icons[0].ID {
		t.Fatal(a.Icons)
	}
	app := map[string]any{"icon_type": "image", "icon": icon}
	if err = a.CollectIcon(app, src.Uploads); err != nil || len(a.Icons) != 1 || app["icon"] != p.Metadata["icon"] {
		t.Fatal(err, app)
	}
	raw, err := json.Marshal([]any{p, a})
	if err != nil || strings.Contains(string(raw), "secret/") || strings.Contains(string(raw), "local-") {
		t.Fatal("workspace paths in package", err)
	}
	// YAML does not need any file access, even for present references.
	src.Uploads = nil
	src.ToolFiles = nil
	y, err := src.Portable(nil)
	if err != nil || len(y.Omitted) != 4 || len(y.WorkspaceSkills) != 3 || y.WorkspaceSkills[1].Priority != 2 || y.WorkspaceSkills[1].Description != "help" {
		t.Fatal(y, err)
	}
	for _, field := range []string{"config_files", "config_skills"} {
		for _, item := range entries(y.Soul[field]) {
			if obj(item)["file_id"] != "" || obj(item)["is_missing"] != true {
				t.Fatal(item)
			}
		}
	}
	if _, err = src.Portable(&AgentAssets{}); err == nil {
		t.Fatal("missing package member accepted")
	}
}

func TestAgentPackageInvalidResources(t *testing.T) {
	for _, raw := range []string{
		`{"config_files":[{"file_kind":"tool_file","name":"../data","file_id":"a"}]}`,
		`{"config_files":[{"file_kind":"tool_file","name":"data","file_id":""}]}`,
		`{"config_files":[{"file_kind":"tool_file","name":"data","is_missing":true,"file_id":"old"}]}`,
		`{"config_skills":[{"name":"Two Words","file_id":"asset"}]}`,
	} {
		src := AgentPackageSource{Metadata: AgentMetadata{Metadata: Metadata{Name: "app"}}, Soul: raw}
		if _, err := src.Portable(nil); err == nil {
			t.Fatal("accepted invalid asset", raw)
		}
	}
	for name, want := range map[string]string{"a.tar.GZ": ".gz", "a.b.资料": ".bin", ".env": ".bin", "....rc": ".bin", "a.csv": ".csv", "name.12345678901234567": ".bin"} {
		if assetExtension(name) != want {
			t.Fatal(name)
		}
	}
	var a AgentAssets
	if err := a.CollectIcon(map[string]any{"icon_type": "image", "icon": "bad"}, map[string]AgentPackageFile{"bad": {Key: "key", Extension: "exe"}}); err == nil {
		t.Fatal("accepted non-image icon")
	}
}
