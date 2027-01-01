package domain

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func checkIssues(t *testing.T, mode, raw string) []GraphIssue {
	t.Helper()
	var graph map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&graph); err != nil {
		t.Fatal(err)
	}
	return CheckGraph(graph, mode)
}

func TestGraphIssueLocations(t *testing.T) {
	issues := checkIssues(t, "workflow", `{"nodes":[null,{},{"id":"n"},{"id":"n","data":{}},{"id":"ans","data":{"type":"answer"}}],"edges":[true]}`)
	want := [][]any{{"nodes", 0}, {"nodes", 1, "id"}, {"nodes", "n", "data"}, {"nodes", 3, "id"}, {"edges", 0}}
	if len(issues) != len(want) {
		t.Fatal(issues)
	}
	for i, loc := range want {
		if issues[i].Code != "graph_invalid" || issues[i].Severity != "error" || !reflect.DeepEqual(issues[i].Loc, loc) {
			t.Fatal(i, issues[i])
		}
	}
	if issues[0].NodeID != nil || issues[3].NodeID == nil || *issues[3].NodeID != "n" {
		t.Fatal(issues)
	}
}

func TestGraphBranchAndOutputChecks(t *testing.T) {
	issues := checkIssues(t, "advanced-chat", `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"note","type":"custom-note","data":{}},
 {"id":"b","data":{"type":"if-else","conditions":[]}},
 {"id":"a","data":{"type":"end","outputs":[{"variable":"output","value_selector":["s","x"]}]}},
 {"id":"z","data":{"type":"end","outputs":[{"variable":" output ","value_selector":["s","y"]}]}}
 ],"edges":[{"id":"gone","source":"b","target":"note","sourceHandle":"bad"},{"source":"b","target":"z","sourceHandle":"true"}]}`)
	codes := make([]string, len(issues))
	for i, item := range issues {
		codes[i] = item.Code
	}
	if !slices.Equal(codes, []string{"mode_incompatible", "mode_incompatible", "edge_endpoint_missing", "branch_handle_invalid", "branch_unconnected", "output_name_duplicate", "output_name_duplicate"}) {
		t.Fatal(issues)
	}
	if !reflect.DeepEqual(issues[2].Loc, []any{"edges", "gone", "target"}) || issues[2].NodeID != nil || issues[3].Message != "sourceHandle 'bad' is not a branch of 'b'; use one of ['false', 'true']" || issues[4].Severity != "warning" ||
		!reflect.DeepEqual(issues[6].Loc, []any{"nodes", "z", "data", "outputs", 0, "variable"}) {
		t.Fatal(issues)
	}
	if rows := checkIssues(t, "workflow", `{"nodes":[{"id":"n","data":{"type":"iteration","start_node_id":"x","iterator_selector":["sys","files"],"output_selector":["sys","files"]}}]}`); len(rows) != 1 || rows[0].Code != "container_start_missing" {
		t.Fatal(rows)
	}
}

func TestNodeFieldChecks(t *testing.T) {
	for typ, versions := range nodeSchemas {
		for version := range versions {
			key := NodeType{Type: typ, Version: version}
			if nodeValidators[key]().schema == nil {
				t.Fatal(key)
			}
		}
	}
	issues := checkIssues(t, "workflow", `{"nodes":[
 {"id":"l","data":{"type":"llm","prompt_template":[],"context":{}}},
 {"id":"s","data":{"type":"start","variables":[{"label":"field"}]}},
 {"id":"w","data":{"type":"not-registered"}},
 {"id":"k","data":{"type":"code","code_language":"python3","code":1,"outputs":[]}}
 ]}`)
	want := [][]any{{"nodes", "l", "data", "model"}, {"nodes", "l", "data", "context", "enabled"}, {"nodes", "s", "data", "variables", 0, "variable"}, {"nodes", "s", "data", "variables", 0, "type"}, {"nodes", "w", "data", "type"}, {"nodes", "k", "data", "code"}, {"nodes", "k", "data", "outputs"}}
	if len(issues) != len(want) {
		t.Fatal(issues)
	}
	for i, loc := range want {
		if !reflect.DeepEqual(issues[i].Loc, loc) {
			t.Fatal(i, issues[i])
		}
	}
	if issues[0].Message != "Field required" || issues[4].Code != "unknown_node_type" || issues[5].Message != "Input should be a valid string" {
		t.Fatal(issues)
	}
}

func TestLegacyNodeInputsRemainIntact(t *testing.T) {
	var graph map[string]any
	if err := json.Unmarshal([]byte(`{"nodes":[
 {"id":"a","data":{"type":"http-request","method":"GET","url":"https://example.org","params":"","headers":"","authorization":{"type":"no-auth"},"body":{"type":"none","data":""}}},
 {"id":"b","data":{"type":"tool","provider_type":"builtin","provider_id":"p","provider_name":"p","tool_name":"n","tool_label":"n","tool_parameters":{"field":"{{#a.body#}}"}}},
 {"id":"c","data":{"type":"knowledge-retrieval-v2","control_space_ids":["019f0000-0000-7000-8000-000000000001"],"metadata_filters":{"node_kinds":["section"]},"query_variable_selector":["sys","query"]}},
 {"id":"d","data":{"type":"agent","version":"2"}},
 {"id":"e","data":{"type":"assigner","version":"2","items":[]}}
 ]}`), &graph); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(graph)
	if issues := CheckGraph(graph, "workflow"); len(issues) != 0 {
		t.Fatal(issues)
	}
	after, _ := json.Marshal(graph)
	if string(before) != string(after) {
		t.Fatal("validation modified draft")
	}
}

func TestAuthoringReferences(t *testing.T) {
	issues := checkIssues(t, "advanced-chat", `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"render","data":{"type":"template-transform","template":"{{name}}","variables":[{"variable":"name","value_selector":["old","text"]}]}},
 {"id":"reply","data":{"type":"answer","answer":"{{#z.text#}} {{#z.text#}} {{#a.text#}} {{#sys.query#}} {{#conversation.name#}} {{#env.value#}} {{#s.text#}}"}},
 {"id":"l","data":{"type":"llm","model":{"provider":"p","name":"m","mode":"chat"},"prompt_template":[],"context":{"enabled":true,"variable_selector":["gone","items"]},"vision":{"enabled":true,"configs":{"variable_selector":["s","files"]}}}}
 ]}`)
	// Match Graphon's set of keys and report repeated templates once, in
	// source order, independent of the Python process's randomized set order.
	want := []string{"render.name reads node 'old', which is not in the graph", "reply.#z.text# reads node 'z', which is not in the graph", "reply.#a.text# reads node 'a', which is not in the graph", "l.#context# reads node 'gone', which is not in the graph"}
	if len(issues) != len(want) {
		t.Fatal(issues)
	}
	for i, issue := range issues {
		if issue.Code != "reference_missing" || issue.NodeID == nil || issue.Message != want[i] || !reflect.DeepEqual(issue.Loc, dataLoc(*issue.NodeID)) {
			t.Fatal(i, issue)
		}
	}
	// An invalid schema skips reference extraction, and the authoring
	// contract does not read End node output bindings as input selectors.
	issues = checkIssues(t, "workflow", `{"nodes":[
 {"id":"a","data":{"type":"code","variables":[{"variable":"p","value_selector":["absent","text"]}],"code_language":"python3","outputs":{}}},
 {"id":"b","data":{"type":"end","outputs":[{"variable":"x","value_selector":["gone","text"]}]}}
 ]}`)
	if len(issues) != 1 || issues[0].Code != "node_data_invalid" {
		t.Fatal(issues)
	}
}

func TestToolAuthDiagnostics(t *testing.T) {
	const draft = `{"nodes":[
 {"id":"root","data":{"type":"tool","provider_type":"plugin","provider_id":"jina","provider_name":"jina","tool_name":"query","tool_label":"Query","credential_source":"end_user","end_user_auth":{"allowed_credential_types":["oauth2"]}}},
 {"id":"reuse","data":{"type":"tool","provider_type":"plugin","provider_id":"langgenius/jina_tool/jina","provider_name":"jina","tool_name":"read","tool_label":"Read","credential_source":"reuse_node","reuse_node_id":"root"}}
 ]}`
	g, err := InspectGraph([]byte(draft), false)
	if err != nil {
		t.Fatal("an incomplete draft is editable", err)
	}
	if g.ValidatePublish(PublishPolicy{}, nil, false) == nil {
		t.Fatal("published without end user requirements")
	}
	issues := checkIssues(t, "workflow", draft)
	if len(issues) != 3 || !reflect.DeepEqual(issues[0].Loc, dataLoc("root", "end_user_auth", "purpose")) ||
		!reflect.DeepEqual(issues[1].Loc, dataLoc("root", "end_user_auth", "oauth_client_type")) || issues[2].Message != "Reuse target 'root' has incomplete authentication settings." {
		t.Fatal(issues)
	}
	completed := strings.Replace(draft, `["oauth2"]`, `["oauth2"],"purpose":"Read","oauth_client_type":"default"`, 1)
	if issues := checkIssues(t, "workflow", completed); len(issues) != 0 {
		t.Fatal(issues)
	}
	for _, bad := range []string{`["api-key","api-key"]`, `["api-key","oauth2","bad"]`} {
		issues = checkIssues(t, "workflow", strings.Replace(draft, `["oauth2"]`, bad, 1))
		if len(issues) != 2 || !reflect.DeepEqual(issues[0].Loc, dataLoc("root", "end_user_auth", "allowed_credential_types")) || issues[1].Message != "Reuse target 'root' must be a tool node with valid authentication settings." {
			t.Fatal(issues)
		}
	}
	invalid := strings.Replace(completed, `"reuse_node_id":"root"`, `"reuse_node_id":"root","test_credential_id":"override"`, 1)
	g, err = InspectGraph([]byte(invalid), false)
	if err != nil || g.ValidatePublish(PublishPolicy{}, nil, false) == nil {
		t.Fatal("reuse cannot override its test credential", err)
	}
	if issues = checkIssues(t, "workflow", invalid); len(issues) != 1 || !reflect.DeepEqual(issues[0].Loc, dataLoc("reuse", "test_credential_id")) {
		t.Fatal(issues)
	}
}

func TestExternalAgentGraphCheck(t *testing.T) {
	data := map[string]any{"type": "agent", "title": "Remote", "version": "2", "agent_node_kind": "external_a2a", "agent_task": "Hi {{#start.name#}}",
		"agent_binding": map[string]any{"binding_type": "roster_agent", "agent_id": "019b68ec-cd66-759f-a923-bac824fca189"}}
	if issues := nodeIssues("remote", data); len(issues) != 0 {
		t.Fatal(issues)
	}
	if issues := AgentGenerationErrors(data); len(issues) != 0 {
		t.Fatal(issues)
	}
	if !DeclaresAgentOutput(data, []string{"text"}) || DeclaresAgentOutput(data, []string{"switch"}) {
		t.Fatal("wrong default external outputs")
	}
	data["retry_config"] = map[string]any{"retry_enabled": true}
	if issues := nodeIssues("remote", data); len(issues) != 1 || issues[0].Code != "node_data_invalid" {
		t.Fatal(issues)
	}
}
