package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// NativeFile resolves a model-produced reference against the tenant, caller
// grants, and files actually published by the indicated backend run.
type NativeFile func(context.Context, domain.AgentSession, string, engine.Fields) (engine.File, error)

type NativeOutputFiles func(*domain.CallLaunch, map[string]bool) (NativeFile, func(engine.Fields) []string)

type nativeCheck struct {
	session domain.AgentSession
	run     string
	resolve NativeFile
}

func nativeType(v any) string {
	switch x := v.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case string:
		return "str"
	case int, int64:
		return "int"
	case json.Number:
		if _, err := x.Int64(); err == nil {
			return "int"
		}
		return "float"
	case float64:
		return "float"
	case []any:
		return "list"
	case engine.Fields:
		return "dict"
	}
	return "unknown"
}

func (c nativeCheck) file(ctx context.Context, raw any) (any, string) {
	fields, ok := raw.(engine.Fields)
	if !ok {
		return nil, "expected canonical file mapping object, got " + nativeType(raw)
	}
	method, ok := fields["transfer_method"].(string)
	if !ok {
		return nil, "file mapping missing transfer_method"
	}
	switch method {
	case "remote_url":
		if url, _ := fields["url"].(string); url == "" {
			return nil, "remote_url file mapping missing url"
		}
	case "tool_file", "local_file", "datasource_file":
		ref, _ := fields["reference"].(string)
		if ref == "" {
			return nil, method + " file mapping missing reference"
		}
		if !strings.HasPrefix(ref, "dify-file-ref:") || (engine.File{Reference: ref}).RelatedID() == ref {
			return nil, method + " file mapping has invalid canonical reference"
		}
	default:
		return nil, "unsupported file transfer_method"
	}
	if len(fields) != 2 {
		return nil, "file mapping contains unexpected fields"
	}
	const denied = "file reference is not accessible to the current tenant"
	if c.resolve == nil {
		return nil, denied
	}
	f, err := c.resolve(ctx, c.session, c.run, maps.Clone(fields))
	if err != nil || f.TransferMethod != method {
		return nil, denied
	}
	if method == "remote_url" && f.RemoteURL != fields["url"] || method != "remote_url" && f.RelatedID() != (engine.File{Reference: fields["reference"].(string)}).RelatedID() {
		return nil, denied
	}
	if _, err = engine.NewValue(f); err != nil {
		return nil, denied
	}
	return f, ""
}

func (c nativeCheck) validate(ctx context.Context, o NativeOutput, raw any) (any, string) {
	valid := false
	switch o.Type {
	case "string":
		_, valid = raw.(string)
	case "boolean":
		_, valid = raw.(bool)
	case "number":
		switch raw.(type) {
		case int, int64, float64, json.Number:
			valid = true
		}
	case "object":
		_, valid = raw.(engine.Fields)
	case "file":
		return c.file(ctx, raw)
	case "array":
		items, ok := raw.([]any)
		if !ok {
			break
		}
		item := o.Item
		if item == nil {
			item = &NativeOutput{Type: "object"}
		}
		values := make([]any, len(items))
		for i, v := range items {
			parsed, reason := c.validate(ctx, *item, v)
			if reason != "" {
				return nil, fmt.Sprintf("items[%d]: %s", i, reason)
			}
			values[i] = parsed
		}
		if item.Type == "file" && len(items) == 0 {
			v, _ := engine.Typed(engine.ArrayFile, values)
			return v, ""
		}
		return values, ""
	}
	if !valid {
		return nil, "expected " + o.Type + ", got " + nativeType(raw)
	}
	return raw, ""
}

type nativeFailure struct {
	field  NativeOutput
	reason string
}

func feedback(failures []nativeFailure) string {
	diagnostics := make([]string, 0, len(failures))
	for _, f := range failures {
		reason, _ := json.Marshal(f.reason)
		diagnostics = append(diagnostics, fmt.Sprintf(`{"field": %q, "expected_type": %q, "reason": %s}`, f.field.Name, f.field.Type, reason))
	}
	return "\n\nThe previous attempt's structured output failed workflow output validation:\n[" + strings.Join(diagnostics, ", ") + "]\nUse the existing conversation context and tool results to correct the failed fields and submit the complete valid structured output again. Call tools only when necessary and within their remaining limits."
}

// Check all declared fields before deciding whether to retry the whole run.
// Only the failing fields contribute to the remaining retry budget.
func (c nativeCheck) apply(ctx context.Context, j NativeJob, raw any, attempt int, log engine.Fields, out *engine.Result) (string, error) {
	payload, isObject := raw.(engine.Fields)
	values := maps.Clone(payload)
	if values == nil {
		values = engine.Fields{}
		if text, ok := raw.(string); ok {
			values["text"] = text
		} else {
			values["result"] = raw
		}
	}
	var failures []nativeFailure
	var checks []engine.Fields
	for _, o := range j.Outputs {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		v, exists := payload[o.Name]
		status := "ready"
		reason := ""
		switch {
		case !isObject:
			reason = "Backend output is not a JSON object."
		case !exists && !o.required():
			status = "not_produced"
		case !exists:
			reason = fmt.Sprintf("Required output '%s' is missing from backend payload.", o.Name)
		default:
			values[o.Name], reason = c.validate(ctx, o, v)
		}
		if reason != "" {
			status = "type_check_failed"
			failures = append(failures, nativeFailure{o, reason})
		}
		checks = append(checks, engine.Fields{"name": o.Name, "type": o.Type, "status": status, "reason": optionalAgentString(reason)})
	}
	if len(checks) != 0 {
		log["output_type_check"] = engine.Fields{"passed": len(failures) == 0, "results": checks}
	}
	if len(failures) > 0 {
		var reasons []string
		decision, budget := "use_default", 0
		for _, f := range failures {
			reasons = append(reasons, f.field.Name+"[type_check]: "+f.reason)
			strategy := f.field.Failure
			if strategy.Retry.Enabled {
				budget = max(budget, strategy.Retry.Max)
			}
			switch strategy.OnFailure {
			case "default_value":
			case "fail_branch":
				decision = "take_fail_branch"
			default:
				if decision != "take_fail_branch" {
					decision = "fail_node"
				}
			}
		}
		reason := strings.Join(reasons, "; ")
		log["output_failure_reason"] = reason
		if attempt < budget {
			log["output_failure_decision"] = "retry"
			return feedback(failures), nil
		}
		log["output_failure_decision"] = decision
		if decision != "use_default" {
			typ := "output_type_check_failed"
			if decision == "take_fail_branch" {
				typ += "_fail_branch"
			}
			return "", &engine.NodeError{Type: typ, Message: reason}
		}
		for _, f := range failures {
			value, reason := c.validate(ctx, f.field, f.field.Failure.Default)
			if reason != "" {
				return "", domain.ErrAgentRequest
			}
			values[f.field.Name] = value
		}
	}
	handle := "source"
	if j.Routes.Enabled {
		selected, _ := values["switch"].(string)
		handle = ""
		for _, route := range j.Routes.Routes {
			if route.ID == selected {
				handle = selected
				break
			}
		}
		if handle == "" {
			return "", &engine.NodeError{Type: "output_route_selection_failed", Message: "Agent output switch must select one configured output route ID."}
		}
	}
	if isObject && c.resolve != nil {
		for k, v := range values {
			if f, ok := c.legacyFiles(ctx, v); ok {
				values[k] = f
			}
		}
	}
	out.Outputs, out.Handle = values, handle
	return "", ctx.Err()
}

// Older Agent versions returned a single bare ToolFile id per object.
// Preserve unrecognized application objects without partial array conversion.
func bareToolID(v any) string {
	m, ok := v.(engine.Fields)
	if !ok || len(m) != 1 {
		return ""
	}
	id, _ := m["id"].(string)
	if id == "" || strings.HasPrefix(id, "dify-file-ref:") {
		return ""
	}
	parsed, _ := domain.MaterialID(id)
	return parsed
}

func (c nativeCheck) legacyFiles(ctx context.Context, v any) (any, bool) {
	one := func(raw any) (any, bool) {
		id := bareToolID(raw)
		if id == "" {
			return nil, false
		}
		f, why := c.file(ctx, engine.Fields{"transfer_method": "tool_file", "reference": engine.FileReference(id)})
		return f, why == ""
	}
	items, array := v.([]any)
	if !array {
		return one(v)
	}
	if len(items) == 0 {
		return nil, false
	}
	if bareToolID(items[0]) == "" {
		return nil, false
	}
	files := make([]any, len(items))
	for i, item := range items {
		f, ok := one(item)
		if !ok {
			return nil, false
		}
		files[i] = f
	}
	return files, true
}

// Scope candidates to the actual terminal payload. A default value, nested
// object, or previous retry cannot introduce an additional protected file.
func outputCandidates(raw any) map[string]bool {
	candidates := map[string]bool{}
	add := func(v any) {
		if id := bareToolID(v); id != "" {
			candidates[id] = true
			return
		}
		obj, ok := v.(engine.Fields)
		if !ok || len(obj) != 2 || obj["transfer_method"] != "tool_file" {
			return
		}
		ref, _ := obj["reference"].(string)
		if strings.HasPrefix(ref, "dify-file-ref:") {
			if id, err := domain.MaterialID(ref); err == nil {
				candidates[id] = true
			}
		}
	}
	values, _ := raw.(engine.Fields)
	for _, v := range values {
		if items, ok := v.([]any); ok {
			for _, item := range items {
				add(item)
			}
		} else {
			add(v)
		}
	}
	return candidates
}
