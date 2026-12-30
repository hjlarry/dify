package generation

import (
	"strings"
	"testing"
)

func TestBuilderConfig(t *testing.T) {
	for _, c := range []struct{ kind, raw, want string }{
		{"code", `{}`, "missing 'config'"},
		{"llm", `{"config":1.2}`, "got float"},
		{"llm", `{"config":null}`, "got NoneType"},
		{"llm", `{"config":{"data":null}}`, "canvas wrapper"},
		{"template-transform", `{"config":{"template":false}}`, "must be a string"},
		{"agent", `{"config":{"agent_strategy_name":"custom"}}`, ""},
		{"agent", `{"config":{"agent_binding":{"binding_type":"roster_agent"}}}`, `[{"loc": ["agent_node_kind"], "type": "missing"}]`},
		{"agent", `{"config":{"version":2,"agent_node_kind":"dify_agent"}}`, `"type": "string_type"`},
		{"agent", `{"config":{"version":"2","agent_node_kind":"dify_agent","agent_declared_outputs":[{"name":"switch","type":"string"}]}}`, `[{"loc": ["declared_outputs"], "type": "value_error"}]`},
		{"agent", `{"config":{"version":"2","agent_node_kind":"dify_agent"}}`, ""},
	} {
		data, issue := ModelObject("Builder 1", c.raw)
		if issue != nil {
			t.Fatal(issue)
		}
		err := ConfigIssue("Builder 1", c.kind, data)
		if (err == nil) != (c.want == "") || err != nil && (err.Code != "INVALID_SCHEMA" || !strings.Contains(err.Detail, c.want)) {
			t.Error(c.kind, c.want, err)
		}
	}
}
