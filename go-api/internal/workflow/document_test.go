package workflow_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/document"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type testDocuments struct{ reads []string }

func (d *testDocuments) Load(_ context.Context, f engine.File, limit int64) ([]byte, error) {
	d.reads = append(d.reads, f.Reference)
	if f.Reference == "denied" {
		return nil, errors.New("file denied")
	}
	return []byte(f.Reference), nil
}
func (d *testDocuments) Render(_ context.Context, src string, args engine.Fields) (string, error) {
	if src != "result {{ value }}" || len(args) != 1 {
		return "", errors.New("invalid template")
	}
	return "result " + args["value"].(string), nil
}

func TestLegacyGlueNodes(t *testing.T) {
	plan, err := workflow.Compiler().Compile([]byte(`{"nodes":[
	{"id":"start","data":{"type":"start"}},
	{"id":"docs","data":{"type":"document-extractor","variable_selector":["sys","files"]}},
	{"id":"list","data":{"type":"list-operator","variable":["docs","text"],"filter_by":{"enabled":true,"conditions":[{"comparison_operator":"contains","value":"keep"}]},"limit":{"enabled":true,"size":1}}},
	{"id":"group","data":{"type":"variable-assigner","variables":[["absent","name"],["list","first_record"]],"output_type":"string"}},
	{"id":"render","data":{"type":"template-transform","variables":[{"variable":"value","value_selector":["group","output"]}],"template":"result {{ value }}"}},
	{"id":"end","data":{"type":"end","outputs":[{"variable":"body","value_selector":["render","output"]}]}}
	],"edges":[{"source":"start","target":"docs"},{"source":"docs","target":"list"},{"source":"list","target":"group"},{"source":"group","target":"render"},{"source":"render","target":"end"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	var files []engine.File
	for _, name := range []string{"discard", "keep 1", "keep 2"} {
		files = append(files, engine.File{TransferMethod: "local_file", Type: "document", Reference: name, Extension: ".txt"})
	}
	pool := engine.NewPool()
	if err := pool.Set(engine.Selector{"sys", "files"}, files); err != nil {
		t.Fatal(err)
	}
	d := &testDocuments{}
	reg := engine.Registry{
		{Type: "start", Version: "1"}:               nodes.Start,
		{Type: "document-extractor", Version: "1"}:  nodes.DocumentExtractor(d, document.Extractor{}, 0),
		{Type: "list-operator", Version: "1"}:       nodes.ListOperator,
		{Type: "variable-aggregator", Version: "1"}: nodes.Aggregate,
		{Type: "template-transform", Version: "1"}:  nodes.TemplateTransform(d, 0),
		{Type: "end", Version: "1"}:                 nodes.End,
	}
	out, err := (engine.Engine{Registry: reg}).Run(t.Context(), plan, pool, nil)
	if err != nil || out.Outputs["body"] != "result keep 1" || !slices.Equal(d.reads, []string{"discard", "keep 1", "keep 2"}) {
		t.Fatal(out, err, d.reads)
	}
	doc, _ := plan.Node("docs")
	run := nodes.DocumentExtractor(d, document.Extractor{}, 16)
	denied := files[0]
	denied.Reference = "denied"
	other := files[0]
	other.Extension = ".unknown"
	for _, tc := range []struct {
		input any
		want  engine.Kind
		bad   string
	}{
		{files[0], engine.String, ""}, {files[:1], engine.ArrayString, ""}, {[]any{}, engine.ArrayString, ""}, {nil, engine.ArrayString, ""},
		{files, "", "FileDownloadError"}, {[]engine.File{files[0], denied}, "", "FileDownloadError"}, {other, "", "UnsupportedFileTypeError"},
	} {
		p := engine.NewPool()
		if err := p.Set(engine.Selector{"sys", "files"}, tc.input); err != nil {
			t.Fatal(err)
		}
		result, err := run(t.Context(), engine.Invocation{Node: doc, Variables: p}, nil)
		if tc.bad != "" {
			var failure *engine.NodeError
			if !errors.As(err, &failure) || failure.Type != tc.bad || result.Outputs != nil {
				t.Fatal(err, result)
			}
		} else {
			v, convertErr := engine.NewValue(result.Outputs["text"])
			if err != nil || convertErr != nil || v.Kind() != tc.want {
				t.Fatal(tc, err, convertErr, v.Kind())
			}
		}
	}
}
