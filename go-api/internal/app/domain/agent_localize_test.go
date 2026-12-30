package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAgentImportReferences(t *testing.T) {
	const src = `{
 "metadata":{"name":"Ada"},
 "omitted_assets":[{"kind":"file","name":"old"}],
 "soul":{
 "config_files":[{"name":"book's.txt","file_id":"x","file_kind":"upload_file"},{"name":"doc","file_id":"z","file_kind":"tool_file"}],
 "config_skills":[{"name":"sk","file_id":"y"}],
 "env":{"secret_refs":[{"name":"API_KEY"}]},
 "human":{"contacts":[{"email":"member@example.org","tenant_id":"other"}]},
 "knowledge":{"sets":[{"id":"k","name":"set","datasets":[{"id":"d","name":"知识"},{"id":"okay"}],"query":{"mode":"user_query"},"retrieval":{"mode":"single"}}],
 "spaces":[{"id":"space","control_space_id":"ef77d8a4-3d82-4c63-b93d-e519f77b5b81","name":"Shared"}]}
 }}`
	var raw map[string]any
	if err := json.Unmarshal([]byte(src), &raw); err != nil {
		t.Fatal(err)
	}
	p, err := ParseAgentPackage(raw)
	if err != nil {
		t.Fatal(err)
	}
	ids := p.References()
	if !ids.ToolFiles["y"] || !ids.ToolFiles["z"] || !ids.Uploads["x"] || !ids.Datasets["d"] || !ids.Datasets["okay"] {
		t.Fatal(ids)
	}
	delete(ids.Datasets, "d")
	delete(ids.Uploads, "x")
	delete(ids.ToolFiles, "y")
	config, warnings, err := p.Resolve("agent", ids)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(config, `"file_id":"x"`) || strings.Contains(config, `"tenant_id":"other"`) || !strings.Contains(config, `"file_id":"z"`) || !strings.Contains(config, "missing-dataset-18c6333765d18bb3") || !strings.Contains(config, `"id":"okay"`) {
		t.Fatal(config)
	}
	want := []string{"file_omitted", "skill_missing", "file_missing", "secret_required", "human_contact_unresolved", "knowledge_unresolved", "knowledge_fs_rebind_required"}
	if len(warnings) != len(want) {
		t.Fatal(warnings)
	}
	for i, code := range want {
		if warnings[i]["code"] != "agent_"+code {
			t.Fatal(warnings[i])
		}
	}
	if warnings[2]["path"] != "agent.soul.config_files.0" || warnings[2]["message"] != `Agent file "book's.txt" is unavailable in the target workspace.` {
		t.Fatal(warnings[2])
	}
	space := obj(entries(obj(p.Soul["knowledge"])["spaces"])[0])
	if space["is_missing"] != true {
		t.Fatal(space)
	}
}

func TestAgentImportNames(t *testing.T) {
	names := AgentImportNames("Example")
	if len(names) != 100 || names[0] != "Example" || names[1] != "Example import" || names[99] != "Example import 99" {
		t.Fatal(names)
	}
	for _, name := range AgentImportNames(strings.Repeat("码", 255)) {
		if !utf8.ValidString(name) || utf8.RuneCountInString(name) != 255 {
			t.Fatal(name)
		}
	}
}
