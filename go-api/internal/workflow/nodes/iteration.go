package nodes

import (
	"context"
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func Iteration(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	cfg := struct {
		Iterator engine.Selector      `json:"iterator_selector"`
		Output   engine.Selector      `json:"output_selector"`
		Parallel bool                 `json:"is_parallel"`
		Count    int                  `json:"parallel_nums"`
		Mode     engine.IterationMode `json:"error_handle_mode"`
		Flatten  bool                 `json:"flatten_output"`
	}{Count: 10, Flatten: true}
	if err := in.Node.Decode(&cfg); err != nil {
		return engine.Result{}, err
	}
	v, ok := in.Variables.Get(cfg.Iterator)
	if !ok {
		return engine.Result{}, &engine.NodeError{Type: "ValueError", Message: fmt.Sprintf("iterator variable ['%s'] not found", strings.Join(cfg.Iterator, "', '"))}
	}
	if v.Kind() == engine.Null {
		v, _ = engine.NewValue([]any{})
	}
	if !v.Kind().Array() {
		return engine.Result{}, &engine.NodeError{Type: "TypeError", Message: fmt.Sprintf("invalid iterator value: %s, please provide a list.", v.Log())}
	}
	if !cfg.Parallel {
		cfg.Count = 1
	}
	return engine.Result{
		Inputs: engine.Fields{"iterator_selector": v.Raw()},
		Await:  engine.Iteration{Items: v, Output: cfg.Output, Mode: cfg.Mode, Flatten: cfg.Flatten, Parallelism: cfg.Count},
	}, nil
}
