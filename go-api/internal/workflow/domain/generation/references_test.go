package generation

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReconcileReferences(t *testing.T) {
	const src = `{"nodes":[
 {"id":"s","data":{"type":"start","variables":[{"variable":"plain","type":"text-input"},{"variable":"upload","type":"file"}]}},
 {"id":"m","data":{"type":"llm"}},
 {"id":"e","data":{"type":"end",
 "text":"{{#sys,query#}} {{#s.lastName#}} {{#s.firstName#}} {{#s.plain.label#}} {{#s.upload.name#}} {{#m.result#}}",
 "options":["s","must_not_inject"],"structured_output":{"required":["m","result"]},
 "selector":"sys , query","other":["sys.query"],"outputs":[{"value_selector":["m","structured_output","one"]}]
 }}],"edges":[]}`
	for _, mode := range []string{"workflow", "advanced-chat"} {
		var g Graph
		if err := json.Unmarshal([]byte(src), &g); err != nil {
			t.Fatal(err)
		}
		g.reconcile(mode)
		end := obj(g.Nodes[2]["data"])
		want := "s"
		size := 5
		if mode == "advanced-chat" {
			want = "sys"
			size = 4
		}
		vars := objects(obj(g.Nodes[0]["data"])["variables"])
		if len(vars) != size || vars[2]["label"] != "First Name" || vars[3]["label"] != "Last Name" {
			t.Fatal(vars)
		}
		if !strings.HasPrefix(text(end["text"]), "{{#"+want+".query#}}") || !strings.HasSuffix(text(end["text"]), "{{#s.plain#}} {{#s.upload.name#}} {{#m.text#}}") {
			t.Fatal(end)
		}
		if !reflect.DeepEqual(end["selector"], []any{want, "query"}) || !reflect.DeepEqual(end["selector"], end["other"]) || !reflect.DeepEqual(objects(end["outputs"])[0]["value_selector"], []any{"m", "text"}) || !reflect.DeepEqual(obj(end["structured_output"])["required"], []any{"m", "result"}) {
			t.Fatal(end)
		}
		before := compact(g)
		g.reconcile(mode)
		if before != compact(g) {
			t.Fatal("non-idempotent reconciliation")
		}
	}
}

func TestOutputContracts(t *testing.T) {
	api := Object{"type": "tool", "provider_type": "api", "provider_id": "00000000-1111-2222-3333-aaaabbbbcccc"}
	if !declares(api, "json") || declares(api, "json.item") || replacement(api, "result", true) != "" {
		t.Fatal("API tool cannot invent output channels")
	}
	code := Object{"type": "code", "outputs": Object{"answer": Object{}}}
	if !declares(code, "answer.n") || declares(code, "result") || replacement(code, "result", true) != "" {
		t.Fatal("renamed undeclared Code output")
	}
	http := Object{"type": "http-request"}
	if replacement(http, "http_response_body", true) != "body" || replacement(http, "http_response_body", false) != "" {
		t.Fatal("ambiguous HTTP identity")
	}
	model := Object{"type": "llm", "structured_output_enabled": true, "structured_output": Object{"schema": Object{"properties": Object{"flag": Object{}}}}}
	if !declares(model, "structured_output.flag") || replacement(model, "result", true) != "" {
		t.Fatal("overrode structured output")
	}
}
