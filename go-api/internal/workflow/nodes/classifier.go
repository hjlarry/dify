package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type category struct{ ID, Name, Label string }

func QuestionClassifier(rt ModelRuntime) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		var cfg struct {
			specialConfig
			Query   engine.Selector `json:"query_variable_selector"`
			Classes []category
		}
		if err := in.Node.Decode(&cfg); err != nil {
			return engine.Result{}, err
		}
		if len(cfg.Classes) == 0 {
			return engine.Result{}, &engine.NodeError{Type: "ValueError", Message: "No classes defined"}
		}
		var choices []engine.Fields
		private := false
		for i, item := range cfg.Classes {
			if item.ID == "" {
				return engine.Result{}, &engine.NodeError{Type: "ValueError", Message: "Class id is required"}
			}
			parts := in.Variables.Render(item.Name)
			cfg.Classes[i].Name = parts.Text()
			if parts.Sensitive() {
				private = true
			}
			if item.Label == "" {
				cfg.Classes[i].Label = fmt.Sprintf("CLASS %d", i+1)
			}
			choices = append(choices, engine.Fields{"category_id": item.ID, "category_name": parts.Text()})
		}
		encoded, err := json.Marshal(choices)
		if err != nil {
			return engine.Result{}, err
		}
		categories, _ := pyjson.Ordered(string(encoded), "")
		call, err := rt.prepare(ctx, in, cfg.Model)
		if err != nil {
			return engine.Result{}, err
		}
		q, _ := in.Variables.Get(cfg.Query)
		call.inputs["query"] = q.Raw()
		if q.Sensitive() {
			call.inputs["query"] = q.Log()
		}
		out := engine.Result{Inputs: call.inputs}
		if err := call.special(ctx, in, cfg.specialConfig, prompts.Classifier, q, categories, private); err != nil {
			return out, err
		}
		started := time.Now()
		var first time.Time
		result, err := call.invoke(ctx, &out, func(chunk provider.Chunk) error {
			if first.IsZero() && chunk.Text() != "" {
				first = time.Now()
			}
			return nil
		})
		if err != nil {
			return out, err
		}
		if !first.IsZero() {
			result.Usage["time_to_first_token"] = first.Sub(started).Round(time.Millisecond).Seconds()
			result.Usage["time_to_generate"] = time.Since(first).Round(time.Millisecond).Seconds()
			out.Process["usage"] = result.Usage
		}
		selection, err := classification(result.Text)
		if err != nil {
			return out, err
		}
		selected := cfg.Classes[0]
		if id, ok := selection["category_id"].(string); ok {
			if _, named := selection["category_name"]; named {
				for _, item := range cfg.Classes {
					if id == item.ID {
						selected = item
					}
				}
			}
		}
		out.Handle = selected.ID
		out.Outputs = engine.Fields{"class_name": selected.Name, "class_label": selected.Label, "class_id": selected.ID, "usage": result.Usage}
		out.Order = []string{"class_name", "class_label", "class_id", "usage"}
		return out, nil
	}
}

func classification(text string) (engine.Fields, error) {
	if strings.Contains(text, "<think>") {
		s := modelStream{separate: true}
		_ = s.feed(text)
		text, _, _ = s.finish()
	}
	text = strings.TrimSpace(text)
	first, last := -1, -1
	for _, mark := range []string{"```json", "```", "``", "`", "{", "["} {
		if first = strings.Index(text, mark); first >= 0 {
			if mark != "{" && mark != "[" {
				first += len(mark)
			}
			break
		}
	}
	if first >= 0 {
		for _, mark := range []string{"```", "``", "`", "}", "]"} {
			if i := strings.LastIndex(text[first:], mark); i >= 0 {
				last = first + i
				if mark == "}" || mark == "]" {
					last++
				}
				break
			}
		}
	}
	if first < 0 || last <= first {
		return nil, &engine.NodeError{Type: "ValueError", Message: "could not find json block in the output."}
	}
	var obj any
	if err := json.Unmarshal([]byte(text[first:last]), &obj); err != nil {
		return nil, &engine.NodeError{Type: "OutputParserError", Message: "got invalid json object."}
	}
	if list, ok := obj.([]any); ok && len(list) == 1 {
		obj = list[0]
	}
	data, ok := obj.(engine.Fields)
	if !ok {
		return nil, &engine.NodeError{Type: "OutputParserError", Message: "got invalid return object."}
	}
	return data, nil
}
