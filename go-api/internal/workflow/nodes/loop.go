package nodes

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type loopVariable struct {
	Label  string      `json:"label"`
	Kind   engine.Kind `json:"var_type"`
	Source string      `json:"value_type"`
	Value  any         `json:"value"`
}

func (v loopVariable) resolve(pool engine.Reader) (engine.Value, error) {
	switch v.Source {
	case "variable":
		path, err := asSelector(v.Value)
		if err == nil {
			if value, found := pool.Get(path); found {
				return value, nil
			}
		}
	case "constant":
		switch v.Kind {
		case engine.ArrayNumber, engine.ArrayString, engine.ArrayObject:
			// The saved editor value is a JSON string for these array types.
			if s, ok := v.Value.(string); ok && s != "" {
				return engine.DecodeValue(v.Kind, []byte(s))
			}
			return engine.Typed(v.Kind, []any{})
		case engine.String, engine.Number, engine.Boolean, engine.Object, engine.ArrayBoolean:
			value, err := engine.Typed(v.Kind, v.Value)
			if s, ok := v.Value.(string); ok && err != nil {
				return engine.DecodeValue(v.Kind, []byte(s))
			}
			return value, err
		}
	}
	return engine.Value{}, errtext.Errorf("Invalid value for loop variable %s", v.Label)
}

type loopConfig struct {
	Count      int            `json:"loop_count"`
	Variables  []loopVariable `json:"loop_variables"`
	Conditions []condition    `json:"break_conditions"`
	Logic      string         `json:"logical_operator"`
}

func Loop(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	var cfg loopConfig
	if err := in.Node.Decode(&cfg); err != nil {
		return engine.Result{}, err
	}
	inputs := engine.Fields{"loop_count": cfg.Count}
	request := engine.Loop{Count: cfg.Count}
	work := in.Variables.Fork()
	for _, entry := range cfg.Variables {
		if err := ctx.Err(); err != nil {
			return engine.Result{}, err
		}
		v, err := entry.resolve(work)
		if err != nil {
			return engine.Result{}, err
		}
		path := engine.Selector{in.Node.ID, entry.Label}
		if err := work.Set(path, v); err != nil {
			return engine.Result{}, err
		}
		w, _ := work.Variable(path)
		request.Initial = append(request.Initial, w)
		inputs[entry.Label] = v.Raw()
	}
	request.Break = cfg.condition()
	return engine.Result{Inputs: inputs, Await: request}, nil
}

func ResumeLoop(node engine.Node) (engine.LoopPredicate, error) {
	var cfg loopConfig
	if err := node.Decode(&cfg); err != nil {
		return nil, err
	}
	return cfg.condition(), nil
}

func (cfg loopConfig) condition() engine.LoopPredicate {
	if len(cfg.Conditions) > 0 {
		group := conditionGroup{Logic: cfg.Logic, Conditions: cfg.Conditions}
		return func(pool engine.Reader) (bool, error) {
			_, _, match, err := group.evaluate(pool)
			return match, err
		}
	}
	return nil
}

func LoopEnd(_ context.Context, _ engine.Invocation, _ engine.Emit) (engine.Result, error) {
	return engine.Result{Inputs: engine.Fields{}, Outputs: engine.Fields{}}, nil
}
