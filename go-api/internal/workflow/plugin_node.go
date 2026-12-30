package workflow

import (
	"context"
	"encoding/json"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

// RunPluginNode mirrors WorkflowEntry.run_free_node. The query is a pool
// value, never a template or user-supplied graph. No workflow run is saved.
func (s *Service) RunPluginNode(ctx context.Context, scope provider.Scope, kind, query, instruction string, model engine.Fields, items []engine.Fields) (engine.Result, error) {
	const id = "1919810"
	selector := engine.Selector{id, "query"}
	data := engine.Fields{"type": kind, "model": model, "instruction": instruction}
	rt := nodes.ModelRuntime{Client: s.Client, Resolve: func(ctx context.Context, t provider.Target) (provider.Model, error) {
		return s.Providers.PluginModel(ctx, scope, t, "workflow", "app")
	}}
	var run engine.Executor
	switch kind {
	case "parameter-extractor":
		data["parameters"], data["query"], data["reasoning_mode"] = items, selector, "function_call"
		run = nodes.ParameterExtractor(rt)
	case "question-classifier":
		data["classes"], data["query_variable_selector"] = items, selector
		run = nodes.QuestionClassifier(rt)
	default:
		return engine.Result{}, provider.ErrInvalid
	}
	raw, err := json.Marshal(engine.Fields{"nodes": []engine.Fields{{"id": id, "data": data}}})
	if err != nil {
		return engine.Result{}, err
	}
	plan, err := Compiler().CompileNode(raw, id)
	if err != nil {
		return engine.Result{}, err
	}
	node, ok := plan.Node(id)
	if !ok {
		return engine.Result{}, engine.ErrMissingNode
	}
	vars := engine.NewPool()
	if err = vars.Set(selector, query); err != nil {
		return engine.Result{}, err
	}
	result, err := run(ctx, engine.Invocation{Node: node, Variables: vars, Attempt: 1}, nil)
	if err != nil {
		// The callback projects a failed node execution as three null fields.
		// Binding and compilation errors occur before there is an execution.
		if result.Inputs != nil && ctx.Err() == nil {
			return engine.Result{}, nil
		}
		return engine.Result{}, err
	}
	b, err := json.Marshal(result.Process["usage"])
	if err != nil {
		return engine.Result{}, err
	}
	usage, err := provider.ReadUsage(b)
	if err != nil {
		return engine.Result{}, err
	}
	result.Process["usage"] = usage
	if kind == "parameter-extractor" {
		delete(result.Process, "finish_reason")
		result.Outputs["__usage"] = usage
	} else {
		if _, ok := result.Process["finish_reason"]; !ok {
			result.Process["finish_reason"] = nil
		}
		result.Outputs["usage"] = usage
	}
	return result, nil
}
