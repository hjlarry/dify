package nodes

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// TriggerFile authorizes a file descriptor from a stored webhook event.
type TriggerFile func(context.Context, engine.Fields) (engine.File, error)

func Trigger(files TriggerFile) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		out := engine.Result{Inputs: in.Variables.ByPrefix(in.Node.ID), Outputs: engine.Fields{}}
		put := func(name string, value any) {
			if _, ok := out.Outputs[name]; !ok {
				out.Order = append(out.Order, name)
			}
			out.Outputs[name] = value
		}
		entries := in.Variables.OrderedEntries()
		if in.Node.Type == "trigger-webhook" {
			payload, _ := out.Inputs["webhook_data"].(engine.Fields)
			if payload == nil {
				payload = engine.Fields{}
			}
			if err := webhookOutputs(ctx, in.Node, payload, files, put); err != nil {
				return out, err
			}
			put("_webhook_raw", payload)
		} else {
			for _, w := range entries {
				if w.Selector[0] == in.Node.ID {
					put(w.Selector[1], w.Value.Raw())
				}
			}
		}
		for _, w := range entries {
			if w.Selector[0] == "sys" {
				put("sys."+w.Selector[1], w.Value.Raw())
			}
		}
		if in.Node.Type != "trigger-webhook" {
			out.Inputs = maps.Clone(out.Outputs)
		}
		if in.Node.Type == "trigger-plugin" {
			data := in.Node.Data()
			out.Metadata = engine.Fields{"trigger_info": engine.Fields{"provider_id": data["provider_id"], "event_name": data["event_name"], "plugin_unique_identifier": data["plugin_unique_identifier"]}}
		}
		return out, nil
	}
}

func webhookOutputs(ctx context.Context, n engine.Node, payload engine.Fields, resolve TriggerFile, put func(string, any)) error {
	var cfg struct {
		ContentType           string `json:"content_type"`
		Headers, Params, Body []struct{ Name, Type string }
	}
	if err := n.Decode(&cfg); err != nil {
		return err
	}
	headers, _ := payload["headers"].(engine.Fields)
	normalized := engine.Fields{}
	clean := func(k string) string { return strings.ReplaceAll(k, "-", "_") }
	for k, v := range headers {
		normalized[strings.ToLower(clean(k))] = v
	}
	for _, field := range cfg.Headers {
		value := headers[field.Name]
		if value == nil {
			value = normalized[strings.ToLower(clean(field.Name))]
		}
		put(clean(field.Name), value)
	}
	params, _ := payload["query_params"].(engine.Fields)
	for _, field := range cfg.Params {
		put(field.Name, params[field.Name])
	}
	body, _ := payload["body"].(engine.Fields)
	files, _ := payload["files"].(engine.Fields)
	for _, field := range cfg.Body {
		raw := body[field.Name]
		switch {
		case cfg.ContentType == "text/plain":
			text := ""
			if value, ok := body["raw"]; ok {
				text = fmt.Sprint(value)
			}
			raw = text
		case cfg.ContentType == "application/octet-stream" || field.Type == "file":
			raw = files[field.Name]
			if cfg.ContentType == "application/octet-stream" {
				raw = body["raw"]
			}
			switch v := raw.(type) {
			case engine.Fields:
				if resolve == nil {
					return engine.ErrType
				}
				file, err := resolve(ctx, v)
				if err != nil {
					return err
				}
				raw = file
			case engine.File:
			case nil:
				raw = files
				if files == nil {
					raw = engine.Fields{}
				}
			default:
				return engine.ErrType
			}
		}
		put(field.Name, raw)
	}
	return nil
}
