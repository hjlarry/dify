package nodes

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const (
	FormFilled  engine.EventKind = "NodeRunHumanInputFormFilled"
	FormTimeout engine.EventKind = "NodeRunHumanInputFormTimeout"
)

// A form belongs to one node execution, including its frame and iteration.
// The repository resolves deadlines atomically and returns authorized files.
type Form struct {
	ID, NodeID, Status, Action, Content string
	Data                                engine.Fields
}
type FormResolver func(context.Context, engine.Invocation) (Form, error)

type formDefinition struct {
	Inputs []struct {
		Name string `json:"output_variable_name"`
		Type string
	}
	Actions []struct{ ID, Title string } `json:"user_actions"`
}

func HumanInput(resolve FormResolver) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		var cfg formDefinition
		if err := in.Node.Decode(&cfg); err != nil {
			return engine.Result{}, err
		}
		if resolve == nil || in.SessionID != "" && in.SessionID != in.ID {
			return engine.Result{}, errors.New("invalid form binding")
		}
		form, err := resolve(ctx, in)
		if err != nil {
			return engine.Result{}, err
		}
		if form.ID == "" || form.ID != in.ID || form.NodeID != in.Node.ID {
			return engine.Result{}, errors.New("unrelated human input form")
		}
		switch form.Status {
		case "waiting":
			return engine.Result{Await: engine.Pause{SessionID: form.ID}}, nil
		case "timeout":
			return formResult("__timeout", "", "", form.Content, nil, nil)
		case "submitted":
			return cfg.complete(form)
		default:
			return engine.Result{}, errors.New("form is no longer resumable")
		}
	}
}

func (cfg formDefinition) complete(form Form) (engine.Result, error) {
	var title string
	found := false
	for _, a := range cfg.Actions {
		if a.ID == form.Action {
			title = a.Title
			found = true
			break
		}
	}
	if !found || form.Action == "" || form.Action == "__timeout" {
		return engine.Result{}, errors.New("invalid human input action")
	}
	inputs := engine.Fields{}
	content := form.Content
	var order []string
	for _, field := range cfg.Inputs {
		if field.Name == "" || strings.HasPrefix(field.Name, "__") {
			return engine.Result{}, errors.New("invalid human input field")
		}
		replacement := ""
		if raw, supplied := form.Data[field.Name]; supplied {
			v, err := engine.NewValue(raw)
			if err != nil {
				return engine.Result{}, err
			}
			if v.Kind() != engine.Null {
				switch field.Type {
				case "file":
					if v.Kind() != engine.FileKind {
						return engine.Result{}, engine.ErrType
					}
					replacement = "[file]"
				case "file-list":
					v, err = engine.Typed(engine.ArrayFile, v.Raw())
					if err != nil {
						return engine.Result{}, err
					}
					replacement = fmt.Sprintf("[%d files]", len(v.Raw().([]any)))
				case "paragraph":
					replacement = v.Diagnostic()
				case "select":
					if v.Kind() != engine.String {
						return engine.Result{}, engine.ErrType
					}
					replacement = v.Text()
				default:
					return engine.Result{}, engine.ErrType
				}
			}
			inputs[field.Name] = v
			order = append(order, field.Name)
		}
		content = strings.ReplaceAll(content, "{{#$output."+field.Name+"#}}", replacement)
	}
	if len(inputs) != len(form.Data) {
		return engine.Result{}, errors.New("unexpected form field")
	}
	return formResult(form.Action, form.Action, title, content, inputs, order)
}

func formResult(handle, action, title, content string, inputs engine.Fields, order []string) (engine.Result, error) {
	if inputs == nil {
		inputs = engine.Fields{}
	}
	outputs := engine.Fields{}
	for k, v := range inputs {
		outputs[k] = v
	}
	for _, v := range [][2]string{{"__action_id", action}, {"__action_value", title}, {"__rendered_content", content}} {
		outputs[v[0]], _ = engine.NewValue(v[1])
		order = append(order, v[0])
	}
	return engine.Result{Handle: handle, Inputs: inputs, Outputs: outputs, Order: order}, nil
}

// FormCompletion matches Dify's completion projection. Raw scheduler events
// remain unchanged, and private workflow-tool events never reach the caller.
func FormCompletion(e engine.Event) (engine.Event, bool) {
	if e.Hidden || e.Kind != engine.NodeRunSucceeded || e.NodeType != "human-input" || e.ExecutorVersion != "1" {
		return engine.Event{}, false
	}
	e.Kind = FormFilled
	if e.Result.Handle == "__timeout" {
		e.Kind = FormTimeout
	}
	return e, true
}
