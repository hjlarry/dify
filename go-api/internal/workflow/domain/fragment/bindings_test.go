package fragment

import (
	"strings"
	"testing"
)

func TestCanvasPromptBindings(t *testing.T) {
	o := EditorOptions{Model: Model{"p", "m"}}
	op := Operation{Kind: "llm", Prompt: "{{ question }} {{#s.text#}}", Inputs: []Input{{Name: "question", Value: "hello"}, {Name: "ref", Source: "s", Output: "text"}, {Name: "nested", Source: "m", Output: "structured_output.count"}}, Fields: []Field{{"age", "integer"}, {"ok", "boolean"}}, Config: Object{"model": Object{"name": "alt"}}}
	d, err := o.shorthand(op)
	if err != nil || obj(d["model"])["name"] != "alt" || obj(d["model"])["provider"] != "p" || jsonText(structuredSchema(d)["required"]) != `["age","ok"]` || obj(list(d["prompt_template"])[0])["text"] != "hello {{#s.text#}}\nnested: {{#m.structured_output.count#}}" {
		t.Fatal(d, err)
	}
	op.Kind = "answer"
	if d, err := o.shorthand(op); err != nil || d["answer"] != "hello {{#s.text#}}\n{{#m.structured_output.count#}}" {
		t.Fatal(d, err)
	}
	for _, bad := range []Operation{
		{Kind: "answer"}, {Kind: "answer", Prompt: "{{unknown}}"}, {Kind: "llm", Prompt: "{{bad"}, {Kind: "llm", Fields: []Field{{"f", "object"}}},
		{Kind: "llm", Config: Object{"model": "not an object"}}, {Kind: "end"}, {Kind: "code", Inputs: op.Inputs},
		{Kind: "code", Fields: []Field{{"f", "number"}, {"f", "number"}}},
		{Kind: "code", Inputs: []Input{{Name: "a", Source: "s", Output: "a b"}}},
		{Kind: "llm", Inputs: []Input{{Name: "a", Value: "pre {{#s.x#}}"}}},
		{Kind: "llm", Inputs: []Input{{Name: "a"}, {Name: "a"}}},
	} {
		if _, err := o.shorthand(bad); err == nil {
			t.Fatal(bad)
		}
	}
	for _, kind := range []string{"code", "end"} {
		d, err := o.shorthand(Operation{Kind: kind, Inputs: []Input{{Name: "x", Value: " {{#s.a.b#}} "}}})
		if err != nil || jsonText(paths(d)) != `[["s","a","b"]]` {
			t.Fatal(d, err)
		}
	}
	d, err = o.shorthand(Operation{Kind: "fail", Prompt: "拒绝\n\""})
	if err != nil || d["code"] != `def main():
    raise ValueError("\u62d2\u7edd\n\"")` {
		t.Fatal(d, err)
	}
}

// spec: workflow-point-and-talk/bind-typed-tool-parameters-with-credential-awareness
func TestCanvasToolBindings(t *testing.T) {
	settings := Object{"tool_parameters": Object{"text": nil, "number": nil, "flag": nil, "units": nil, "list": nil, "unused": nil}, "paramSchemas": []any{
		Object{"name": "number", "type": "number"}, Object{"name": "flag", "type": "boolean"}, Object{"name": "units", "type": "select"}, Object{"name": "list", "type": "array"},
		Object{"name": "key", "type": "secret-input"}, Object{"name": "threshold", "type": "number", "form": "form"},
	}}
	o := EditorOptions{Tool: func(Operation) (Object, error) { return settings, nil }}
	op := Operation{Kind: "tool", Inputs: []Input{{Name: "text", Value: "{{#s.text#}}"}, {Name: "number", Value: "-02"}, {Name: "flag", Value: " FALSE "}, {Name: "units", Value: "km"}, {Name: "list", Source: "m", Output: "json"}, {Name: "threshold", Value: "0.25"}}}
	data, err := o.shorthand(op)
	if err != nil || jsonText(data["tool_parameters"]) != `{"flag":{"type":"constant","value":false},"list":{"type":"variable","value":["m","json"]},"number":{"type":"constant","value":-2},"text":{"type":"mixed","value":"{{#s.text#}}"},"units":{"type":"constant","value":"km"}}` || jsonText(data["tool_configurations"]) != `{"threshold":{"type":"constant","value":0.25}}` {
		t.Fatal(data, err)
	}
	if len(obj(settings["tool_parameters"])) != 6 || settings["tool_configurations"] != nil {
		t.Fatal("catalogue mutated")
	}
	for _, bad := range []Input{{Name: "key", Value: "hidden"}, {Name: "threshold", Value: "{{#n.value#}}"}, {Name: "flag", Value: "0"}, {Name: "other"}, {Name: "number", Value: "NaN"}, {Name: "number", Value: "word"}} {
		op.Inputs = []Input{bad}
		if _, err := o.shorthand(op); err == nil || strings.Contains(err.Error(), "hidden") {
			t.Fatal(bad)
		}
	}
}
