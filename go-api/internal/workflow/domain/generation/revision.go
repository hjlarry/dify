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
