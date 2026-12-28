package usecase

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func draftValue(node, name, id string, v engine.Value) (domain.DraftValue, error) {
	kind := v.Kind()
	if kind.Numeric() {
		kind = engine.Number
	}
	raw, err := json.Marshal(v.Raw())
	if err != nil {
		return domain.DraftValue{}, err
	}
	return domain.DraftValue{Node: node, Name: name, Execution: id, Kind: string(kind), Body: string(raw), Visible: true,
		Editable: node != "sys" || name == "query" || name == "files"}, nil
}

// DraftOutputs keeps typed values for downstream debug runs. Exposure through
// history and events is handled separately, including masking sensitive output.
func DraftOutputs(n domain.NodeRecord, result engine.Result, nested bool) ([]domain.DraftValue, error) {
	if nested && n.Type != "assigner" || n.Status == "retry" || n.Status == "paused" {
		return nil, nil
	}
	var out []domain.DraftValue
	nodeValues := false
	if n.Type == "assigner" {
		for _, w := range result.Writes {
			if len(w.Selector) != 2 || w.Selector[0] != "conversation" {
				continue
			}
			v, err := draftValue("conversation", w.Selector[1], "", w.Value)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
	} else {
		for _, k := range slices.Sorted(maps.Keys(result.Outputs)) {
			if n.Type == "llm" && k == "finish_reason" || n.Type == "loop" && k == "loop_round" {
				continue
			}
			node, name := n.Node, k
			if n.Type == "start" || strings.HasPrefix(n.Type, "trigger-") {
				prefix, key, ok := strings.Cut(k, ".")
				if ok {
					switch prefix {
					case "env", "conversation":
						// Never copy decrypted environment data or reset draft conversation state.
						continue
					case "sys":
						node, name = prefix, key
					}
				}
			}
			raw := result.Outputs[k]
			if x, ok := raw.(interface{ RuntimeValue() engine.Value }); ok {
				raw = x.RuntimeValue()
			}
			val, err := engine.NewValue(raw)
			if err != nil {
				return nil, err
			}
			v, err := draftValue(node, name, n.ID, val)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
			nodeValues = nodeValues || node == n.Node
		}
	}
	if !nodeValues {
		out = append(out, domain.DraftValue{Node: n.Node, Name: "__dummy__", Kind: string(engine.Null), Body: "null", Execution: n.ID})
	}
	return out, nil
}
