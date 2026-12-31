package nodes

import (
	"context"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type assignment struct {
	Path      engine.Selector `json:"variable_selector"`
	Input     string          `json:"input_type"`
	Operation string          `json:"operation"`
	Value     any             `json:"value"`
}

func asSelector(raw any) (engine.Selector, error) {
	if path, ok := raw.(engine.Selector); ok {
		return path, nil
	}
	parts, ok := raw.([]any)
	if !ok || len(parts) < 2 {
		return nil, engine.ErrSelector
	}
	path := make(engine.Selector, len(parts))
	for i, v := range parts {
		key, ok := v.(string)
		if !ok {
			return nil, engine.ErrSelector
		}
		path[i] = key
	}
	return path, nil
}

func missing(path engine.Selector) error {
	return errtext.Errorf("Variable ['%s'] not found", strings.Join(path, "', '"))
}

func AssignV1(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	var cfg struct {
		Target engine.Selector `json:"assigned_variable_selector"`
		Source engine.Selector `json:"input_variable_selector"`
		Mode   string          `json:"write_mode"`
	}
	if err := in.Node.Decode(&cfg); err != nil {
		return engine.Result{}, err
	}
	target, ok := in.Variables.Variable(cfg.Target)
	if !ok {
		return engine.Result{}, errors.New("assigned variable not found")
	}
	var raw any
	switch cfg.Mode {
	case "clear":
		raw = zero(target.Value.Kind())
	case "append", "over-write":
		value, ok := in.Variables.Get(cfg.Source)
		if !ok {
			return engine.Result{}, errors.New("input value not found")
		}
		raw = value.Raw()
		if cfg.Mode == "append" && !target.Value.Kind().Array() {
			return engine.Result{}, errors.New("append mode requires an array variable")
		}
	default:
		return engine.Result{}, errors.New("invalid write mode")
	}
	value, err := assignValue(target.Value, cfg.Mode, raw)
	if err != nil {
		return engine.Result{}, err
	}
	target.Value = value
	return assignmentResult(engine.Fields{"value": raw}, []engine.Write{target}, false), nil
}

// V2 is atomic. Later items see earlier pending updates, but neither the
// caller nor the parent frame observes a partially applied group.
func AssignV2(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	var cfg struct {
		Items []assignment `json:"items"`
	}
	if err := in.Node.Decode(&cfg); err != nil {
		return engine.Result{}, err
	}
	inputs := assignmentInputs(in.Node, cfg.Items)
	work := in.Variables.Fork()
	seen := map[[2]string]bool{}
	var order []engine.Selector
	for _, item := range cfg.Items {
		if err := ctx.Err(); err != nil {
			return engine.Result{}, err
		}
		changed, err := item.apply(work)
		if err != nil {
			return engine.Result{Inputs: inputs}, &engine.NodeError{Message: err.Error()}
		}
		if changed && !seen[[2]string(item.Path)] {
			seen[[2]string(item.Path)] = true
			order = append(order, item.Path)
		}
	}
	writes := make([]engine.Write, 0, len(order))
	for _, path := range order {
		w, _ := work.Variable(path)
		writes = append(writes, w)
	}
	return assignmentResult(inputs, writes, true), nil
}

func assignmentInputs(n engine.Node, items []assignment) engine.Fields {
	inputs := n.Data()
	for k, v := range (engine.Fields{"title": "", "desc": nil, "version": "2", "error_strategy": nil, "default_value": nil, "container_id": n.Owner,
		"retry_config": engine.Fields{"max_retries": 0, "retry_enabled": false, "retry_interval": 0}}) {
		if _, exists := inputs[k]; !exists {
			inputs[k] = v
		}
	}
	rows := make([]engine.Fields, 0, len(items))
	for _, item := range items {
		rows = append(rows, engine.Fields{"variable_selector": item.Path, "input_type": item.Input, "operation": item.Operation, "value": item.Value})
	}
	inputs["items"] = rows
	return inputs
}

func assignmentResult(inputs engine.Fields, writes []engine.Write, includeValues bool) engine.Result {
	process := engine.Fields{}
	updates := make([]engine.Fields, 0, len(writes))
	for _, w := range writes {
		if includeValues {
			process[w.Name] = w.Value.Raw()
		}
		updates = append(updates, engine.Fields{"name": w.Selector[1], "selector": w.Selector, "value_type": w.Value.Kind(), "new_value": w.Value.Raw()})
	}
	process["__updated_variables"] = updates
	return engine.Result{Inputs: inputs, Process: process, Outputs: engine.Fields{}, Writes: writes}
}

func (item assignment) apply(pool *engine.Pool) (bool, error) {
	target, ok := pool.Variable(item.Path)
	if !ok {
		return false, missing(item.Path)
	}
	kind := target.Value.Kind()
	op := item.Operation
	arithmetic := op == "+=" || op == "-=" || op == "*=" || op == "/="
	arrayOp := op == "append" || op == "extend" || op == "remove-first" || op == "remove-last"
	scalar := kind.Numeric() || kind == engine.Boolean || kind == engine.String || kind == engine.Object
	switch {
	case op == "clear" || op == "over-write":
	case op == "set" && (scalar || kind == engine.Secret):
	case arithmetic && kind.Numeric():
	case arrayOp && kind.Array():
	default:
		return false, errtext.Errorf("Operation %s is not supported for type %s", op, kind)
	}
	raw := item.Value
	switch {
	case item.Input == "variable" && !arithmetic && op != "set":
		if op != "clear" && op != "remove-first" && op != "remove-last" && raw != nil {
			path, err := asSelector(raw)
			if err != nil {
				return false, err
			}
			source, ok := pool.Get(path)
			if !ok {
				return false, missing(path)
			}
			if source.Kind() == engine.Null {
				return false, nil
			}
			raw = source.Raw()
		}
	case item.Input == "constant" && scalar && (op == "set" || op == "over-write" || arithmetic):
		if s, ok := raw.(string); ok && op == "set" && kind == engine.Object {
			parsed, err := engine.DecodeValue(engine.Object, []byte(s))
			if err != nil {
				return false, errtext.New("Invalid input value for object")
			}
			raw = parsed.Raw()
		}
	default:
		return false, errtext.Errorf("Input type %s is not supported for operation %s", item.Input, op)
	}
	if kind == engine.ArrayFile && op != "clear" && op != "remove-first" && op != "remove-last" {
		return false, errtext.New("Invalid input value for file array")
	}
	value, err := assignValue(target.Value, op, raw)
	if err != nil {
		return false, err
	}
	target.Value = value
	_, err = pool.Apply(target)
	return err == nil, err
}
