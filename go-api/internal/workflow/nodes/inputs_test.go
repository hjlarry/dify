package nodes_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func inputNode(t *testing.T, fields string) engine.Node {
	t.Helper()
	p, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start","variables":`+fields+`}}],"edges":[]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("s")
	return n
}

func TestStartInputCompatibility(t *testing.T) {
	root := inputNode(t, `[{"variable":"t","type":"paragraph","required":true,"max_length":3},{"variable":"n","type":"number"},{"variable":"c","type":"checkbox"},{"variable":"s","type":"select","options":["x","y"],"default":"x"},{"variable":"o","type":"json_object","json_schema":"{\"type\":\"object\",\"required\":[\"b\"]}"}]`)
	args := engine.Fields{"extra": true, "t": "甲\x00👍", "n": " 9007199254740993 ", "c": " off ", "o": json.Number("0")}
	values, err := nodes.PrepareInputs(t.Context(), root, args, nil)
	if err != nil || !slices.Equal(values.Order, []string{"t", "n", "c", "s", "o"}) || len(values.Inputs) != 5 || values.Inputs["t"] != "甲👍" || values.Inputs["n"] != int64(9007199254740993) || values.Inputs["c"] != false || values.Inputs["s"] != "x" || values.Inputs["o"] != int64(0) {
		t.Fatal(values, err)
	}
	for k, val := range (engine.Fields{"t": "###超", "n": "1e2", "c": []any{engine.Fields{}}, "s": "z", "o": "str"}) {
		if _, err = nodes.PrepareInputs(t.Context(), root, engine.Fields{"t": "好", k: val}, nil); err == nil {
			t.Fatal("accepted", k)
		}
	}
	if _, err = nodes.PrepareInputs(t.Context(), root, engine.Fields{}, nil); err == nil {
		t.Fatal("missing required value")
	}
	allow, err := nodes.PrepareInputs(t.Context(), root, engine.Fields{"t": "t", "n": " ", "c": []any{"a"}}, nil)
	if err != nil || allow.Inputs["n"] != nil || len(allow.Inputs["c"].([]any)) != 1 {
		t.Fatal(allow, err)
	}
	pool := engine.NewPool()
	obj, _ := engine.NewValue(engine.Fields{"a": 1})
	if err := pool.Set(engine.Selector{"s", "o"}, obj); err != nil {
		t.Fatal(err)
	}
	if _, err = nodes.Start(t.Context(), engine.Invocation{Node: root, Variables: pool}, nil); err == nil {
		t.Fatal("ignored string JSON schema")
	}
}

func TestStartDefaultFileAuthorization(t *testing.T) {
	root := inputNode(t, `[{"variable":"f","type":"file","required":true,"default":{"transferMethod":"local_file","supportFileType":"document","uploadedId":"id"},"allowed_file_types":["custom"],"allowed_file_extensions":[".DAt"]},{"variable":"docs","type":"file-list","max_length":1,"allowed_file_types":["document"]}]`)
	doc := engine.File{Type: "document", Reference: "id", Extension: "dat", TransferMethod: "local_file"}
	denied := errors.New("not a configured default")
	resolve := func(_ context.Context, raw engine.Fields, fromDefault bool) (engine.File, error) {
		if !fromDefault {
			return engine.File{}, denied
		}
		if raw["upload_file_id"] != "id" || raw["type"] != "document" || raw["transfer_method"] != "local_file" {
			t.Fatal(raw)
		}
		return doc, nil
	}
	values, err := nodes.PrepareInputs(t.Context(), root, engine.Fields{"docs": []any{doc}}, resolve)
	if err != nil || values.Inputs["f"] != doc || values.Inputs["docs"].([]any)[0] != doc {
		t.Fatal(values, err)
	}
	_, err = nodes.PrepareInputs(t.Context(), root, engine.Fields{"f": engine.Fields{"type": "document", "transfer_method": "local_file", "upload_file_id": "id"}}, resolve)
	if !errors.Is(err, denied) {
		t.Fatal("promoted supplied file to configured default", err)
	}
	other := doc
	other.Extension = "exe"
	if _, err = nodes.PrepareInputs(t.Context(), root, engine.Fields{"f": other}, resolve); err == nil {
		t.Fatal("ignored custom whitelist")
	}
	if _, err = nodes.PrepareInputs(t.Context(), root, engine.Fields{"docs": []any{doc, doc}}, resolve); err == nil {
		t.Fatal("ignored file count")
	}
	const params = `[{"name":"docs"},{"name":"f"},{"name":"user_files"}]`
	values, err = nodes.WorkflowInputs(t.Context(), root, params, `{"file_upload":{"enabled":true}}`, engine.Fields{"docs": []any{"", nil}, "user_files": []any{doc}}, resolve)
	if err != nil || len(values.Files) != 1 || values.Files[0] != doc || len(values.Inputs["docs"].([]any)) != 0 || values.Inputs["f"] != doc || len(values.Inputs) != 2 {
		t.Fatal(values, err)
	}
}
func TestWorkflowDeclaration(t *testing.T) {
	root := inputNode(t, `[{"variable":"v","type":"select","options":["a","b"],"required":true},{"variable":"k","type":"number","default":2}]`)
	row := provider.WorkflowTool{Parameters: `[{"name":"v","form":"llm","description":"pick"},{"name":"k","form":"form"}]`, Features: "{}", Description: "Choose"}
	binding, err := nodes.WorkflowDeclaration(root, row)
	if err != nil {
		t.Fatal(err)
	}
	binding.Invoke = func(ctx context.Context, args engine.Fields, _ func(provider.ToolMessage) error) (engine.Usage, error) {
		form, err := nodes.WorkflowInputs(ctx, root, row.Parameters, row.Features, args, nil)
		if err != nil || form.Inputs["v"] != "a" || form.Inputs["k"] == nil {
			t.Fatal(form, err)
		}
		return engine.Usage{}, nil
	}
	fn, err := nodes.BindAgentFunction(t.Context(), nodes.ToolSpec{Provider: "workflow", ID: "id", Name: "flow"}, binding, nil)
	if err != nil {
		t.Fatal(err)
	}
	props := fn.Prompt["parameters"].(engine.Fields)["properties"].(engine.Fields)
	if len(props) != 1 || len(props["v"].(engine.Fields)["enum"].([]any)) != 2 || fn.Prompt["description"] != "Choose" {
		t.Fatal(fn.Prompt)
	}
	emit := func(provider.ToolMessage) error { return nil }
	if _, err := fn.Invoke(t.Context(), "a", emit); err != nil {
		t.Fatal(err)
	}
	if _, err := fn.Invoke(t.Context(), engine.Fields{"v": "a", "k": 3}, emit); err == nil {
		t.Fatal("form override")
	}
	row.Parameters = `[{"name":"unknown","form":"llm"}]`
	if _, err := nodes.WorkflowDeclaration(root, row); err == nil {
		t.Fatal("stale field")
	}
}
