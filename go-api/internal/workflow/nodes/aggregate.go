package nodes

import (
	"context"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Aggregate selects the first present variable in each group. Explicit
// null, an empty array, false and zero are all present bindings.
func Aggregate(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	type group struct {
		Name      string `json:"group_name"`
		Variables []engine.Selector
	}
	var cfg struct {
		Variables []engine.Selector
		Advanced  struct {
			Enabled bool `json:"group_enabled"`
			Groups  []group
		} `json:"advanced_settings"`
	}
	if err := in.Node.Decode(&cfg); err != nil {
		return engine.Result{}, err
	}
	groups := cfg.Advanced.Groups
	if !cfg.Advanced.Enabled {
		groups = []group{{Name: "output", Variables: cfg.Variables}}
	}
	out := engine.Result{Inputs: engine.Fields{}, Outputs: engine.Fields{}}
	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return engine.Result{}, err
		}
		for _, path := range g.Variables {
			v, ok := in.Variables.Get(path)
			if !ok {
				continue
			}
			raw := engine.SelectedOutput(in.Variables, path, v)
			if cfg.Advanced.Enabled {
				raw = engine.Fields{"output": raw}
			}
			if _, seen := out.Outputs[g.Name]; !seen {
				out.Order = append(out.Order, g.Name)
			}
			out.Outputs[g.Name] = raw
			input := v.Raw()
			if v.Sensitive() {
				input = v.Log()
			}
			out.Inputs[strings.Join(path[1:], ".")] = input
			break
		}
	}
	return out, nil
}
