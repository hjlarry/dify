package domain

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestWorkflowToolRetarget(t *testing.T) {
	same, a, b := uuid.NewString(), uuid.NewString(), uuid.NewString()
	tools := []PackagedTool{{ProviderID: same, Name: "ignored"}, {ProviderID: a, Name: "find"}, {ProviderID: b, Name: "find"}}
	targets := PlanWorkflowTools(tools, map[string]string{same: "local", uuid.NewString(): "find", uuid.NewString(): "find_2"})
	if targets[same].Create || targets[same].Name != "local" || targets[a].Name != "find_3" || targets[b].Name != "find_4" || !targets[b].Create || targets[b].ProviderID == targets[a].ProviderID {
		t.Fatal(targets)
	}
	main := map[string]any{"type": "tool", "provider_type": "workflow", "provider_id": a}
	legacy := map[string]any{"type": "workflow", "provider_name": same}
	classic := map[string]any{"provider_type": "workflow", "provider_id": b}
	plugin := map[string]any{"provider_type": "builtin", "provider_id": a}
	absent := map[string]any{"type": "workflow", "provider_name": "unknown"}
	params := map[string]any{"mytools": map[string]any{"value": []any{legacy, plugin, absent}}}
	graph := map[string]any{"nodes": []any{map[string]any{"data": main}, map[string]any{"data": map[string]any{"type": "agent", "agent_parameters": params}}}}
	d := Document{Workflow: &WorkflowDocument{Graph: graph}, Model: map[string]any{"agent_mode": map[string]any{"tools": []any{classic}}}}
	want := []string{a, b, same, "unknown"}
	slices.Sort(want)
	if !reflect.DeepEqual(want, d.WorkflowToolIDs()) {
		t.Fatal(d.WorkflowToolIDs())
	}
	d.RetargetWorkflowTools(targets)
	if main["tool_name"] != "find_3" || main["provider_id"] != targets[a].ProviderID || legacy["provider_name"] != same || legacy["tool_name"] != "local" || classic["tool_name"] != "find_4" || classic["provider_id"] != targets[b].ProviderID || plugin["tool_name"] != nil || absent["tool_name"] != nil {
		t.Fatal(d)
	}
}

func TestWorkflowToolManifest(t *testing.T) {
	doc := `{"id":"w_000001","path":"w_000001.ifpkg","sha256":"` + strings.Repeat("a", 64) + `","size":"9.0","provider_id":"` + uuid.NewString() + `","name":"run_1","label":"","description":"","icon":{"content":"A","background":"b","extra":3},"labels":[],"parameters":[{"name":"x","form":"llm","description":"X"}],"privacy_policy":""}`
	var p PackagedTool
	if err := json.Unmarshal([]byte(doc), &p); err != nil || p.Size != 9 || len(p.Icon) != 2 {
		t.Fatal(p, err)
	}
	for _, pair := range [][2]string{{"run_1", "bad-name"}, {"w_000001.ifpkg", "w_000002.ifpkg"}, {"llm", "invalid"}, {"9.0", "-1"}, {"privacy_policy", "extra"}, {p.ProviderID, "invalid"}} {
		if err := json.Unmarshal([]byte(strings.Replace(doc, pair[0], pair[1], 1)), &p); err == nil {
			t.Error(pair)
		}
	}
}
