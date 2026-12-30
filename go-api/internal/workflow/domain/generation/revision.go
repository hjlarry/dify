package generation

import (
	"encoding/json"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

type Revision struct {
	Current, Instruction, IdealOutput string
}

type PriorRun struct {
	NodeType, ErrorMessage string
	Data                   json.RawMessage
}

func (r Revision) Prompts(prior PriorRun) (string, string, error) {
	system := modifyRule
	if prior.NodeType == "code" {
		system = modifyCode
	}
	last := "null"
	if len(prior.Data) != 0 {
		last = pyjson.Format(prior.Data, true)
	}
	instruction := strings.ReplaceAll(r.Instruction, "{{#last_run#}}", last)
	instruction = strings.ReplaceAll(instruction, "{{#current#}}", orNull(r.Current))
	instruction = strings.ReplaceAll(instruction, "{{#error_message#}}", orNull(prior.ErrorMessage))
	// Use a struct so the fields reach the model in the same order as Python.
	data, err := json.Marshal(struct {
		Current     string          `json:"current"`
		LastRun     json.RawMessage `json:"last_run"`
		Instruction string          `json:"instruction"`
		IdealOutput string          `json:"ideal_output"`
	}{r.Current, prior.Data, instruction, r.IdealOutput})
	if err != nil {
		return "", "", err
	}
	return system, pyjson.Format(data, true), nil
}

func orNull(v string) string {
	if v == "" {
		return "null"
	}
	return v
}

func RevisionOutput(raw string) (map[string]any, bool) {
	text, ok := modelJSON(raw, true)
	var out map[string]any
	if !ok || json.Unmarshal([]byte(text), &out) != nil {
		return nil, false
	}
	return out, true
}

type agentEvent struct {
	Status json.RawMessage `json:"status"`
	Error  json.RawMessage `json:"error"`
	Data   json.RawMessage `json:"data"`
}

func NodeContext(kind, status string, message *string, inputs json.RawMessage, events string) (PriorRun, error) {
	out := PriorRun{NodeType: kind}
	if message != nil {
		out.ErrorMessage = *message
	}
	log := []agentEvent{}
	if strings.HasPrefix(strings.TrimSpace(events), "[") {
		if err := json.Unmarshal([]byte(events), &log); err != nil {
			return PriorRun{}, err
		}
	}
	data, err := json.Marshal(struct {
		Inputs json.RawMessage `json:"inputs"`
		Status string          `json:"status"`
		Error  *string         `json:"error"`
		Log    []agentEvent    `json:"agent_log"`
	}{inputs, status, message, log})
	out.Data = data
	return out, err
}

// A revision request, unlike an initial generation, separates stop
// sequences and drops nonpositive token caps before calling the provider.
func RevisionParameters(raw map[string]any) (map[string]any, []string) {
	out := make(map[string]any, len(raw))
	stop := []string{}
	for k, v := range raw {
		if k == "stop" {
			list, _ := v.([]any)
			for _, item := range list {
				s, ok := item.(string)
				if !ok {
					stop = []string{}
					break
				}
				stop = append(stop, s)
			}
			continue
		}
		if k == "max_tokens" || k == "max_output_tokens" {
			switch n := v.(type) {
			case json.Number:
				if f, err := n.Float64(); err == nil && f <= 0 {
					continue
				}
			case float64:
				if n <= 0 {
					continue
				}
			case int:
				if n <= 0 {
					continue
				}
			}
		}
		out[k] = v
	}
	return out, stop
}

// Default editor content counts as an empty program for a code node.
func IsInitial(current, language string) bool {
	if current == "" {
		return true
	}
	switch language {
	case "python3":
		return current == "\ndef main(arg1: str, arg2: str):\n    return {\n        \"result\": arg1 + arg2,\n    }\n"
	case "javascript":
		return current == "\nfunction main({arg1, arg2}) {\n    return {\n        result: arg1 + arg2\n    }\n}\n"
	default:
		return false
	}
}

// Editing is allowed on an incomplete graph, before it can be compiled.
func NodeKind(raw, id string) string {
	var graph struct {
		Nodes []struct {
			ID   string
			Data struct{ Type string }
		}
	}
	if json.Unmarshal([]byte(raw), &graph) == nil {
		for _, n := range graph.Nodes {
			if n.ID == id {
				return n.Data.Type
			}
		}
	}
	return ""
}
