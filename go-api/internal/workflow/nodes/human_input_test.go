package nodes_test

import (
	"context"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestHumanInputV1(t *testing.T) {
	p, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"review","data":{"type":"human-input","inputs":[{"type":"paragraph","output_variable_name":"note"},{"type":"file","output_variable_name":"attachment"},{"type":"file-list","output_variable_name":"files"}],"user_actions":[{"id":"yes","title":"Approve"}]}}],"edges":[{"source":"s","target":"review"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("review")
	in := engine.Invocation{ID: "form-2", SessionID: "form-2", Node: n}
	file := engine.File{Filename: "合同", Type: "document", TransferMethod: "local_file", Reference: "file"}
	form := nodes.Form{ID: in.ID, NodeID: n.ID, Status: "submitted", Action: "yes", Content: "{{#$output.note#}} {{#$output.attachment#}} {{#$output.files#}}", Data: engine.Fields{"note": "确认", "attachment": file, "files": []engine.File{file, file}}}
	fn := nodes.HumanInput(func(context.Context, engine.Invocation) (nodes.Form, error) { return form, nil })
	out, err := fn(t.Context(), in, nil)
	if err != nil || out.Handle != "yes" || out.Outputs["__action_value"].(engine.Value).Text() != "Approve" || out.Outputs["__rendered_content"].(engine.Value).Text() != "确认 [file] [2 files]" || out.Outputs["files"].(engine.Value).Kind() != engine.ArrayFile {
		t.Fatal(out, err)
	}
	form.Status = "timeout"
	out, err = fn(t.Context(), in, nil)
	if err != nil || out.Handle != "__timeout" || len(out.Inputs) != 0 || len(out.Outputs) != 3 {
		t.Fatal(out, err)
	}
	for _, state := range []string{"expired", "submitted", "unknown", "waiting"} {
		form.Action = "unavailable"
		form.Status = state
		if state == "waiting" {
			form.ID = "other"
		}
		if _, err = fn(t.Context(), in, nil); err == nil {
			t.Fatal(state)
		}
	}
}
