package nodes_test

import (
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestAnswerAttachmentsAndSegmentOffsets(t *testing.T) {
	p, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"a","data":{"type":"answer","answer":"答🙂{{#s.miss#}}{{#s.doc#}} {{#sys.files#}}"}}],"edges":[{"source":"s","target":"a"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	doc := engine.File{Filename: "文", Type: "document", TransferMethod: "local_file", Reference: "one", URL: "doc"}
	img := engine.File{Filename: "猫", Type: "image", TransferMethod: "local_file", Reference: "two", URL: "pic"}
	pool := engine.NewPool()
	if err = pool.Set(engine.Selector{"s", "doc"}, doc); err != nil {
		t.Fatal(err)
	}
	if err = pool.Set(engine.Selector{"sys", "files"}, []engine.File{img}); err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("a")
	result, err := nodes.Answer(t.Context(), engine.Invocation{Node: n, Variables: pool}, nil)
	if err != nil || result.Outputs["answer"] != "答🙂[文](doc) ![猫](pic)" || !slices.Equal(result.SegmentEnds, []int{2, 2, 10, 11, 20}) {
		t.Fatal(result, err)
	}
	files := result.Outputs["files"].(engine.Value)
	if files.Kind() != engine.ArrayFile || !slices.Equal(files.Raw().([]any), []any{doc, img}) {
		t.Fatal(files)
	}
}
