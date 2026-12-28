package nodes_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func invocation(t *testing.T, data string, pool *engine.Pool) engine.Invocation {
	t.Helper()
	p, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"job","data":`+data+`}],"edges":[{"source":"s","target":"job"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("job")
	if pool == nil {
		pool = engine.NewPool()
	}
	return engine.Invocation{Node: n, Variables: pool, ID: "execution", FrameID: "root", RunID: "run", Attempt: 1}
}

type codeCall func(ctx context.Context, language, code string, inputs engine.Fields) (engine.Fields, error)

func (fn codeCall) Execute(ctx context.Context, language, code string, inputs engine.Fields) (engine.Fields, error) {
	return fn(ctx, language, code, inputs)
}

type renderCall func(ctx context.Context, source string, inputs engine.Fields) (string, error)

func (fn renderCall) Render(ctx context.Context, source string, inputs engine.Fields) (string, error) {
	return fn(ctx, source, inputs)
}

func TestCodeLimitsAndTemplate(t *testing.T) {
	pool := engine.NewPool()
	secret, _ := engine.Typed(engine.Secret, "private")
	empty, _ := engine.Typed(engine.ArrayFile, []any{})
	if _, err := pool.Apply(engine.Write{Selector: engine.Selector{"env", "key"}, Value: secret}, engine.Write{Selector: engine.Selector{"sys", "files"}, Value: empty}); err != nil {
		t.Fatal(err)
	}
	limits := nodes.DefaultCodeLimits()
	limits.StringLength = 4
	limits.NumberArray = 2
	limits.Depth = 2
	for _, tc := range []struct{ schema, response, kind, check string }{
		{`{"type":"number"}`, `true`, "", `1`},
		{`{"type":"number"}`, `9223372036854775808`, "OutputValidationError", "out of range"},
		{`{"type":"number"}`, `1e-28`, "OutputValidationError", "precision"},
		{`{"type":"array[object]","children":{"name":{"type":"string"}}}`, `[{"name":"中\u0000文"},null]`, "", `[{"name":"中文"},null]`},
		{`{"type":"object"}`, `{"data":{"next":"a"}}`, "DepthLimitError", "too deep"},
		{`{"type":"array[number]"}`, `[1,2,3]`, "OutputValidationError", "elements"},
		{`{"type":"array[number]"}`, `[true,false]`, "", `[1,0]`},
		{`{"type":"string"}`, `"🙂🙂🙂🙂🙂"`, "OutputValidationError", "characters"},
		{`{"type":"object","children":{"total":{"type":"number"}}}`, `{}`, "OutputValidationError", "out.total is missing"},
		{`{"type":"object","children":{}}`, `{"extra":1}`, "CodeNodeError", "validated"},
		{`{"type":"array[boolean]"}`, `[true,null,false]`, "", `[true,null,false]`},
	} {
		in := invocation(t, `{"type":"code","code_language":"javascript","variables":[{"variable":"secret","value_selector":["env","key"]},{"variable":"files","value_selector":["sys","files"]}],"code":"function main() {}","outputs":{"out":`+tc.schema+`}}`, pool)
		fn := nodes.Code(codeCall(func(_ context.Context, lang, code string, inputs engine.Fields) (engine.Fields, error) {
			if lang != "javascript" || code != "function main() {}" || inputs["secret"] != "private" || inputs["files"] != nil {
				t.Error("wrong variables")
			}
			d := json.NewDecoder(strings.NewReader(tc.response))
			d.UseNumber()
			var v any
			if err := d.Decode(&v); err != nil {
				return nil, err
			}
			return engine.Fields{"out": v}, nil
		}), limits)
		out, err := fn(t.Context(), in, nil)
		if out.Inputs["secret"] == secret.Text() {
			t.Fatal("secret leaked into inputs")
		}
		if tc.kind != "" {
			var e *engine.NodeError
			if !errors.As(err, &e) || e.Type != tc.kind || !strings.Contains(e.Message, tc.check) {
				t.Fatal(tc, err)
			}
		} else if b, _ := json.Marshal(out.Outputs["out"]); err != nil || string(b) != tc.check {
			t.Fatal(tc, string(b), err)
		}
	}
	in := invocation(t, `{"type":"template-transform","template":"{{ quote }}","variables":[{"variable":"quote","value_selector":["s","missing"]}]}`, nil)
	render := renderCall(func(_ context.Context, source string, v engine.Fields) (string, error) {
		if source != "{{ quote }}" || len(v) != 1 || v["quote"] != nil {
			t.Error("invalid arguments")
		}
		return "你好", nil
	})
	out, err := nodes.TemplateTransform(render, 2)(t.Context(), in, nil)
	if err != nil || out.Outputs["output"] != "你好" {
		t.Fatal(out, err)
	}
	if _, err = nodes.TemplateTransform(render, 1)(t.Context(), in, nil); err == nil {
		t.Fatal("template exceeded limit")
	}
}
