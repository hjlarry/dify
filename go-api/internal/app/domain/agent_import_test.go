package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseAgentDocument(t *testing.T) {
	const data = `{
 "kind":"app","version":"0.7.0","app":{"mode":"agent","name":"Agent"},
 "agent":{"package_ref":"a"},"site":{"title":"test","description":null},
 "agent_packages":{"a":{"metadata":{"name":"Writer"},"soul":{
 "model":{"model_provider":"provider","plugin_id":"foo/demo","model":"m","credential_ref":{"id":"local-id","type":"model","provider":"provider"}},
 "tools":{"dify_tools":[{"provider_type":"builtin","provider_id":"jina","tool_name":"use","credential_ref":{"type":"tool","id":"local-id","provider":"jina"},"runtime_parameters":{"api_key":"private-value","password":"private-value","mode":"keep"}}]}},
 "omitted_assets":[{"name":"upload","kind":"file","size":1}],
 "workspace_skills":[{"name":"demo","priority":2}]
 }}
 }`
	parse := func(raw string) (AgentDocument, error) {
		t.Helper()
		var value map[string]any
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&value); err != nil {
			t.Fatal(err)
		}
		return ParseAgentDocument(value)
	}
	d, err := parse(data)
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.Package()
	if err != nil || p.Schema != 1 || p.WorkspaceSkills[0].Priority != 2 || p.Omitted[0]["name"] != "upload" || d.Site["title"] != "test" {
		t.Fatal(p, err)
	}
	b, err := json.Marshal(p.Soul)
	if err != nil || strings.Contains(string(b), "local-id") || strings.Contains(string(b), "private-value") || !strings.Contains(string(b), "keep") {
		t.Fatal(err, string(b))
	}
	for _, replacement := range [][2]string{
		{`"kind":"app"`, `"kind":"app","workflow":{}`},
		{`"title":"test"`, `"code":"foreign"`},
		{`"name":"Writer"`, `"name":""`},
		{`"package_ref":"a"`, `"package_ref":"other"`},
		{`"kind":"file"`, `"kind":"other"`},
		{`"priority":2`, `"priority":-1`},
		{`"priority":2`, `"priority":1,"key":"foreign"`},
		{`"version":"0.7.0"`, `"version":"0.7.0","dependencies":[{}]`},
		{`"metadata":`, `"schema_version":"1","metadata":`},
	} {
		if _, err = parse(strings.Replace(data, replacement[0], replacement[1], 1)); err == nil {
			t.Fatal(replacement)
		}
	}
}
