package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type Thought struct {
	ID, Message                                     string
	Position                                        int
	Text, Answer, Tool, Input, Observation, Process string
	Files                                           []string
	Labels, Meta                                    provider.Object
	Usage                                           provider.Usage
	Created                                         time.Time
}

type ToolCall struct {
	ID     string          `json:"tool_call_id"`
	Name   string          `json:"tool_name"`
	Input  json.RawMessage `json:"input"`
	Output *string         `json:"output"`
	Meta   provider.Object `json:"meta"`
}

type orderedCalls struct {
	Calls []ToolCall `json:"fc_tool_calls_v1"`
}

// SetCalls keeps the public name-keyed fields used by existing clients.
// Repeated names also need the private, ordered record for later model turns.
func (t *Thought) SetCalls(calls []ToolCall) error {
	if len(calls) == 0 {
		return nil
	}
	names := make([]string, len(calls))
	inputs := map[string]json.RawMessage{}
	outputs := map[string]string{}
	if t.Labels == nil {
		t.Labels = provider.Object{}
	}
	if t.Meta == nil {
		t.Meta = provider.Object{}
	}
	for i, call := range calls {
		if call.Name == "" || strings.Contains(call.Name, ";") || !json.Valid(call.Input) || call.Meta == nil {
			return ErrInvalid
		}
		names[i], inputs[call.Name] = call.Name, call.Input
		if t.Labels[call.Name] == nil {
			t.Labels[call.Name] = provider.Object{"en_US": call.Name, "zh_Hans": call.Name}
		}
		if call.Output != nil {
			outputs[call.Name] = *call.Output
			t.Meta[call.Name] = call.Meta
		}
	}
	t.Tool = strings.Join(names, ";")
	input, err := json.Marshal(inputs)
	if err != nil {
		return err
	}
	t.Input = string(input)
	t.Observation, t.Process = "", ""
	if len(outputs) > 0 {
		data, err := json.Marshal(outputs)
		if err != nil {
			return err
		}
		t.Observation = string(data)
	}
	if len(inputs) < len(calls) {
		data, err := json.Marshal(orderedCalls{calls})
		if err != nil {
			return err
		}
		t.Process = string(data)
	}
	return nil
}

// A partial or misaligned sidecar must never move one tool's result to
// another position. Validate the private record as a unit before using it.
func (t Thought) ordered(names []string) []ToolCall {
	if t.Process == "" {
		return nil
	}
	var data map[string][]map[string]json.RawMessage
	if json.Unmarshal([]byte(t.Process), &data) != nil || len(data) != 1 {
		return nil
	}
	list := data["fc_tool_calls_v1"]
	if len(list) != len(names) {
		return nil
	}
	calls := make([]ToolCall, len(list))
	for i, row := range list {
		c := &calls[i]
		if len(row) != 5 || string(row["tool_call_id"]) == "null" || json.Unmarshal(row["tool_call_id"], &c.ID) != nil ||
			json.Unmarshal(row["tool_name"], &c.Name) != nil || c.Name != names[i] || row["input"] == nil ||
			json.Unmarshal(row["output"], &c.Output) != nil || json.Unmarshal(row["meta"], &c.Meta) != nil || c.Meta == nil {
			return nil
		}
		c.Input = row["input"]
	}
	return calls
}

func (t Thought) Calls() []ToolCall {
	if t.Tool == "" {
		return nil
	}
	names := strings.Split(t.Tool, ";")
	calls := t.ordered(names)
	if calls == nil {
		var inputs, outputs map[string]json.RawMessage
		if json.Unmarshal([]byte(t.Input), &inputs) != nil {
			inputs = nil
		}
		if json.Unmarshal([]byte(t.Observation), &outputs) != nil {
			outputs = nil
		}
		for _, name := range names {
			input := inputs[name]
			if len(input) == 0 {
				input = json.RawMessage("{}")
			}
			output := t.Observation
			if raw := outputs[name]; raw != nil {
				if string(raw) == "null" {
					output = ""
				} else if json.Unmarshal(raw, &output) != nil {
					output = string(raw)
				}
			}
			calls = append(calls, ToolCall{Name: name, Input: input, Output: &output, Meta: provider.Object{}})
		}
	}
	ids := make(map[string]bool, len(calls))
	for _, call := range calls {
		ids[call.ID] = true
	}
	seen := map[string]bool{}
	for i := range calls {
		call := &calls[i]
		if strings.TrimSpace(call.ID) == "" || seen[call.ID] {
			base := fmt.Sprintf("%s:%d:%s", t.ID, i, call.Name)
			seed := base
			for suffix := 1; ; suffix++ {
				call.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte(seed)).String()
				if !seen[call.ID] && !ids[call.ID] {
					break
				}
				seed = fmt.Sprintf("%s:%d", base, suffix)
			}
		}
		seen[call.ID] = true
		if call.Output == nil {
			call.Output = new(string)
		}
	}
	return calls
}

func (t Thought) Prompts() []provider.Object {
	message := provider.Object{"role": "assistant", "content": t.Text}
	result := []provider.Object{message}
	var tools []provider.Object
	for _, call := range t.Calls() {
		tools = append(tools, provider.Object{"id": call.ID, "type": "function", "function": provider.Object{"name": call.Name, "arguments": pyjson.Format(call.Input, true)}})
		result = append(result, provider.Object{"role": "tool", "name": call.Name, "tool_call_id": call.ID, "content": *call.Output})
	}
	if len(tools) > 0 {
		message["tool_calls"] = tools
	}
	return result
}
