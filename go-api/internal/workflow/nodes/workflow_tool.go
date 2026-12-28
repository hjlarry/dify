package nodes

import (
	"context"
	"fmt"
	"maps"
	"slices"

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
	raw := engine.Fields{}
	var files []engine.File
	for _, key := range order {
		v, err := engine.NewValue(values[key])
		if err != nil {
			return engine.Result{}, nil, err
		}
		raw[key] = v.Raw()
		collectFiles(raw[key], &files)
		if key == "files" || key == "text" || key == "json" {
			continue
		}
		result.Outputs[key] = v
		result.Order = append(result.Order, key)
	}
	text, err := engine.ObjectText(raw, order)
	if err != nil {
		return engine.Result{}, nil, err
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
