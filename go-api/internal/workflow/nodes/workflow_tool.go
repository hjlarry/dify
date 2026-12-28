package nodes

import (
	"context"
	"fmt"
	"maps"
	"slices"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// WorkflowSource is scoped to one authorized, published version. The
// resolver supplies prepared form inputs, its own environment and registry.
type WorkflowSource struct {
	ID        string
	Plan      *engine.Plan
	Pool      *engine.Pool
	Registry  engine.Registry
	LogInputs engine.Fields
}

type ResolveWorkflow func(context.Context, engine.Invocation) (WorkflowSource, error)

func WorkflowTool(limit int, resolve ResolveWorkflow) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		if in.Depth >= limit {
			return engine.Result{}, &engine.NodeError{Type: "ValueError", Message: fmt.Sprintf("Max workflow call depth %d reached.", limit)}
		}
		src, err := resolve(ctx, in)
		if err != nil {
			return engine.Result{}, err
		}
		if src.LogInputs == nil {
			src.LogInputs = engine.Fields{}
		}
		return engine.Result{Inputs: src.LogInputs, Await: WorkflowRequest(limit, in, src)}, nil
	}
}

func WorkflowRequest(limit int, in engine.Invocation, src WorkflowSource) engine.Subworkflow {
	return engine.Subworkflow{
		SourceID: src.ID, Plan: src.Plan, Variables: src.Pool, Registry: src.Registry, MaxDepth: limit,
		Project: func(values engine.Fields, order []string) (engine.Result, []engine.Chunk, error) {
			return workflowOutputs(in.Node.ID, values, order)
		},
	}
}

func workflowOutputs(node string, values engine.Fields, order []string) (engine.Result, []engine.Chunk, error) {
	result := engine.Result{Outputs: engine.Fields{}}
	raw, files, text, err := workflowValues(values, order)
	if err != nil {
		return engine.Result{}, nil, err
	}
	for _, k := range order {
		if k == "text" || k == "files" || k == "json" {
			continue
		}
		result.Outputs[k], _ = engine.NewValue(values[k])
		result.Order = append(result.Order, k)
	}
	attachments, err := engine.Typed(engine.ArrayFile, files)
	if err != nil {
		return engine.Result{}, nil, err
	}
	payload, err := engine.Typed(engine.ArrayObject, []any{raw})
	if err != nil {
		return engine.Result{}, nil, err
	}
	result.Outputs["text"], _ = engine.NewValue(text)
	result.Outputs["files"] = attachments
	result.Outputs["json"] = payload
	result.Order = append(result.Order, "text", "files", "json")
	path := engine.Selector{node, "text"}
	return result, []engine.Chunk{{Selector: path, Text: text}, {Selector: path, Final: true}}, nil
}

func workflowValues(values engine.Fields, order []string) (engine.Fields, []engine.File, string, error) {
	raw := engine.Fields{}
	var files []engine.File
	for _, key := range order {
		v, err := engine.NewValue(values[key])
		if err != nil {
			return nil, nil, "", err
		}
		raw[key] = v.Raw()
		collectFiles(raw[key], &files)
	}
	text, err := engine.ObjectText(raw, order)
	return raw, files, text, err
}

func collectFiles(value any, files *[]engine.File) {
	switch x := value.(type) {
	case engine.File:
		*files = append(*files, x)
	case engine.Fields:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			collectFiles(x[k], files)
		}
	case []any:
		for _, v := range x {
			collectFiles(v, files)
		}
	}
}

// EmitWorkflowTool projects an independent, blocking tool invocation. Its
// structured output is suppressed for agents that already consume the text.
func EmitWorkflowTool(ctx context.Context, out engine.Outcome, files FileAccess, emit func(provider.ToolMessage) error) error {
	raw, attachments, text, err := workflowValues(out.Outputs, out.OutputOrder)
	if err != nil {
		return err
	}
	for _, f := range attachments {
		m := provider.ToolMessage{Type: "file", Meta: engine.Fields{"tool_file_id": f.RelatedID()}}
		if f.TransferMethod != "tool_file" {
			data, err := loadFile(ctx, files, f, maxToolBytes)
			if err != nil {
				return err
			}
			m = provider.ToolMessage{Type: "blob", Message: engine.Fields{"blob": data}, Meta: engine.Fields{"filename": f.Filename, "mime_type": f.MIMEType}}
		}
		if err = emit(m); err != nil {
			return err
		}
	}
	for _, k := range out.OutputOrder {
		if k == "files" || k == "text" || k == "json" {
			continue
		}
		if err = emit(provider.ToolMessage{Type: "variable", Message: engine.Fields{"variable_name": k, "variable_value": raw[k]}}); err != nil {
			return err
		}
	}
	if err = emit(provider.ToolMessage{Type: "text", Message: engine.Fields{"text": text}}); err != nil {
		return err
	}
	return emit(provider.ToolMessage{Type: "json", Message: engine.Fields{"json_object": raw, "suppress_output": true}})
}
