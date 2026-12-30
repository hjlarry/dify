package domain

import "testing"

func TestAgentPackageManifest(t *testing.T) {
	src := AgentPackageSource{
		Metadata:  AgentMetadata{Metadata: Metadata{Name: "Agent"}},
		Soul:      `{"config_skills":[{"name":"one","file_id":"cfg"}],"config_files":[{"name":"example.md","file_id":"doc","file_kind":"tool_file"}]}`,
		ToolFiles: map[string]AgentPackageFile{"cfg": {Key: "skill"}, "doc": {Key: "file"}},
	}
	var a AgentAssets
	p, err := src.Portable(&a)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.CollectWorkspaceSkills([]PackageSkill{{Name: "two", Key: "workspace"}}, &a); err != nil {
		t.Fatal(err)
	}
	doc := AgentDocument{Version: DSLVersion, Kind: "app", App: map[string]any{"name": "app", "mode": "agent"}, Agent: AgentPackageReference{"agent_1"}, Packages: map[string]AgentPackage{"agent_1": p}}
	if _, err = doc.Package(); err != nil {
		t.Fatal(err)
	}
	if err = a.Validate(p); err != nil {
		t.Fatalf("valid agent resources: %v (%T)", err, p.Soul["schema_version"])
	}
	if err = a.Validate(p, p); err != nil {
		t.Fatal("sharing a validated group across apps", err)
	}
	doc.Agent.PackageRef = "missing"
	if _, err = doc.Package(); err == nil {
		t.Fatal("mismatched package reference")
	}
	for _, bad := range []AgentAssets{
		{Skills: a.Skills}, {Files: a.Files}, {Skills: append(a.Skills, a.Skills[0]), Files: a.Files},
		{Skills: a.Skills, Files: []AgentAsset{{ID: "f_000001", Path: "f_000001.a/b"}}},
		{Skills: a.Skills, Files: append(a.Files, AgentAsset{ID: "f_000002", Path: "f_000002.x"})},
	} {
		if bad.Validate(p) == nil {
			t.Fatal("inconsistent manifest")
		}
	}
	a.Skills[0].Name = "two"
	if a.Validate(p) == nil {
		t.Fatal("duplicate skill name")
	}
	a.Skills[0].Name = "one"
	p.WorkspaceSkills = append(p.WorkspaceSkills, p.WorkspaceSkills[0])
	if a.Validate(p) == nil {
		t.Fatal("duplicate workspace binding")
	}
}

func TestAgentPackageIconIndex(t *testing.T) {
	image := map[string]any{"icon_type": "image", "icon": "i_000001"}
	emoji := map[string]any{"icon_type": "emoji", "icon": "📦"}
	var a AgentAssets
	if a.ValidateIcons(image) == nil {
		t.Fatal("missing image")
	}
	a.Icons = []AgentAsset{{ID: "i_000001", Path: "i_000001.webp"}}
	if a.ValidateIcons(emoji) == nil || a.ValidateIcons(image, image, emoji) != nil {
		t.Fatal("shared image")
	}
	a.Icons = append(a.Icons, a.Icons[0])
	if a.ValidateIcons(image) == nil {
		t.Fatal("duplicate icon")
	}
}
