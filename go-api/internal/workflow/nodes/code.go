package nodes

import (
	"context"
	"errors"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type CodeRunner interface {
	Execute(context.Context, string, string, engine.Fields) (engine.Fields, error)
}

type Renderer interface {
	Render(context.Context, string, engine.Fields) (string, error)
}

type variableSelector struct {
	Name string          `json:"variable"`
	Path engine.Selector `json:"value_selector"`
}

func selectedInputs(in engine.Invocation, selectors []variableSelector, code bool) (engine.Fields, engine.Fields) {
	args, logged := engine.Fields{}, engine.Fields{}
	for _, sel := range selectors {
		value, _ := in.Variables.Get(sel.Path)
		raw := value.Raw()
		if code && value.Kind() == engine.ArrayFile && len(raw.([]any)) == 0 {
			raw = nil
		}
		args[sel.Name], logged[sel.Name] = raw, raw
		if value.Sensitive() {
			logged[sel.Name] = value.Log()
		}
	}
	return args, logged
}

func Code(runner CodeRunner, limits CodeLimits) engine.Executor {
	if limits == (CodeLimits{}) {
		limits = DefaultCodeLimits()
	}
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		var cfg struct {
			Language  string `json:"code_language"`
			Code      string
			Variables []variableSelector
			Outputs   map[string]codeField
		}
		if err := in.Node.Decode(&cfg); err != nil {
			return engine.Result{}, err
		}
		if cfg.Language != "python3" && cfg.Language != "javascript" || cfg.Outputs == nil {
			return engine.Result{}, errors.New("invalid code node configuration")
		}
		if err := limits.schema(cfg.Outputs, 1); err != nil {
			return engine.Result{}, err
		}
		args, logged := selectedInputs(in, cfg.Variables, true)
		out := engine.Result{Inputs: logged}
		if runner == nil {
			return out, &engine.NodeError{Type: "CodeExecutionError", Message: "Code execution service is unavailable"}
		}
		outputs, err := runner.Execute(ctx, cfg.Language, cfg.Code, args)
		if err != nil {
			return out, err
		}
		value, err := engine.NewValue(outputs)
		if err != nil {
			return out, validation("Invalid code output.")
		}
		normalized := value.Raw().(engine.Fields)
		if err = limits.object(ctx, normalized, cfg.Outputs, "", 1); err != nil {
			return out, err
		}
		out.Outputs = normalized
		out.Order = slices.Sorted(maps.Keys(normalized))
		return out, nil
	}
}

func TemplateTransform(renderer Renderer, limit int) engine.Executor {
	if limit <= 0 {
		limit = 400000
	}
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		var cfg struct {
			Variables []variableSelector
			Template  string
		}
		if err := in.Node.Decode(&cfg); err != nil {
			return engine.Result{}, err
		}
		args, logged := selectedInputs(in, cfg.Variables, false)
		out := engine.Result{Inputs: logged}
		if renderer == nil {
			return out, errors.New("Code execution service is unavailable")
		}
		text, err := renderer.Render(ctx, cfg.Template, args)
		if err != nil {
			return out, err
		}
		if utf8.RuneCountInString(text) > limit {
			return out, errtext.Errorf("Output length exceeds %d characters", limit)
		}
		out.Outputs = engine.Fields{"output": text}
		return out, nil
	}
}
