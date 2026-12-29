package parity

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestGraphonCompilationParity(t *testing.T) {
	for name, s := range corpusFor(t) {
		t.Run(name, func(t *testing.T) {
			checkCompilation(t, s)
		})
	}
}

func checkFrames(t *testing.T, p *engine.Plan) {
	t.Helper()
	for _, id := range p.NodeIDs() {
		n, _ := p.Node(id)
		if n.Execution == engine.Container {
			child, err := n.Child()
			if err != nil {
				t.Fatal(id, err)
			}
			checkFrames(t, child)
		}
	}
}

func checkCompilation(t *testing.T, s scenario) {
	t.Helper()
	p, err := workflow.CompileDSL(s.Case.Workflow, "")
	reject := s.Expected.Rejection
	if reject["stage"] == "graph_init" {
		want := reject["message"]
		// The Python schema library includes an input preview and a
		// versioned documentation URL. Avoid echoing submitted values.
		if reject["type"] == "ValidationError" {
			want, _, _ = strings.Cut(want, " [type=")
		}
		if err == nil || err.Error() != want {
			t.Fatalf("compile: got %v, want %s", err, want)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	checkFrames(t, p)
}
