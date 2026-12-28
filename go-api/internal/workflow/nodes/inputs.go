package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// InputFileResolver authorizes wire references. Only defaults from the
// stored Start definition may use the app author's configured uploads.
type InputFileResolver func(ctx context.Context, ref engine.Fields, authorDefault bool) (engine.File, error)

type InputValues struct {
	Inputs engine.Fields
	Order  []string
	Files  []any
}

type startField struct {
	Variable, Type string
	Default        any
	Required       bool
	Options        []string
	Max            int      `json:"max_length"`
	Types          []string `json:"allowed_file_types"`
	Extensions     []string `json:"allowed_file_extensions"`
	Methods        []string `json:"allowed_file_upload_methods"`
}

func startFields(root engine.Node) ([]startField, error) {
	var form struct{ Variables []startField }
	if root.Type != "start" || root.Decode(&form) != nil {
		return nil, engine.ErrType
	}
	return form.Variables, nil
}

func PrepareInputs(ctx context.Context, root engine.Node, args engine.Fields, resolve InputFileResolver) (InputValues, error) {
	fields, err := startFields(root)
	if err != nil {
		return InputValues{}, err
	}
	return prepareInputs(ctx, fields, args, resolve)
}

func prepareInputs(ctx context.Context, fields []startField, args engine.Fields, resolve InputFileResolver) (InputValues, error) {
	out := InputValues{Inputs: engine.Fields{}}
	for _, field := range fields {
		if err := ctx.Err(); err != nil {
			return InputValues{}, err
		}
		k := field.Variable
		if _, seen := out.Inputs[k]; seen || k == "" {
			return InputValues{}, engine.ErrType
		}
		val, err := field.input(ctx, args[k], resolve)
		if err != nil {
			return InputValues{}, err
		}
		out.Inputs[k] = val
		out.Order = append(out.Order, k)
	}
	return out, nil
}

func (f startField) input(ctx context.Context, value any, resolve InputFileResolver) (any, error) {
	isFile := f.Type == "file" || f.Type == "file-list"
	fromDefault := value == nil
	if fromDefault {
		if f.Required && !(isFile && !empty(f.Default)) {
			return nil, fmt.Errorf("%s is required in input form", f.Variable)
		}
		value = f.Default
		if value == nil {
			return nil, nil
		}
	}
	if isFile && !f.Required && value == "" {
		return nil, nil
	}
	k := f.Variable
	switch value.(type) {
	case json.Number, int:
		number, err := engine.NewValue(value)
		if err != nil {
			return nil, err
		}
		value = number.Raw()
	}
	switch f.Type {
	case "text-input", "paragraph", "select":
		s, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("(type '%s') %s in input form must be a string", f.Type, k)
		}
		if f.Type == "select" {
			if !slices.Contains(f.Options, s) {
				v, _ := engine.NewValue(f.Options)
				return nil, fmt.Errorf("%s in input form must be one of the following: %s", k, v.Diagnostic())
			}
		} else if f.Max > 0 && utf8.RuneCountInString(s) > f.Max {
			return nil, fmt.Errorf("%s in input form must be less than %d characters", k, f.Max)
		}
	case "number":
		if s, ok := value.(string); ok && strings.TrimSpace(s) == "" {
			return nil, nil
		}
		if b, ok := value.(bool); ok {
			return b, nil
		}
		if n, ok := value.(json.Number); ok {
			return n, nil
		}
		n, ok := converted(engine.Number, value, false)
		if !ok {
			return nil, fmt.Errorf("%s in input form must be a valid number", k)
		}
		return n, nil
	case "checkbox":
		switch v := value.(type) {
		case string:
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "true", "1", "yes", "on":
				return true, nil
			case "false", "0", "no", "off":
				return false, nil
			}
		case engine.Fields:
			return nil, engine.ErrType
		case []any:
			for _, item := range v {
				if _, isObject := item.(engine.Fields); isObject {
					return nil, engine.ErrType
				}
			}
		default:
			if n, ok := converted(engine.Number, v, false); ok {
				switch n {
				case int64(1), float64(1):
					return true, nil
				case int64(0), float64(0):
					return false, nil
				}
			}
		}
	case "json_object":
		if _, ok := value.(engine.Fields); !ok && !empty(value) {
			return nil, fmt.Errorf("%s in input form must be a dict", k)
		}
	case "file":
		return f.file(ctx, value, fromDefault, resolve)
	case "file-list":
		list, ok := value.([]any)
		if !ok {
			return nil, fmt.Errorf("%s in input form must be a list of files", k)
		}
		if f.Max > 0 && len(list) > f.Max {
			return nil, fmt.Errorf("%s in input form must be less than %d files", k, f.Max)
		}
		files := make([]any, len(list))
		for i, item := range list {
			file, err := f.file(ctx, item, fromDefault, resolve)
			if err != nil {
				return nil, err
			}
			files[i] = file
		}
		return files, nil
	default:
		return nil, engine.ErrType
	}
	if s, ok := value.(string); ok {
		return strings.ReplaceAll(s, "\x00", ""), nil
	}
	return value, nil
}

func (f startField) file(ctx context.Context, raw any, fromDefault bool, resolve InputFileResolver) (engine.File, error) {
	file, ok := raw.(engine.File)
	if !ok {
		ref, ok := raw.(engine.Fields)
		if !ok || resolve == nil {
			return engine.File{}, fmt.Errorf("%s in input form must be a file", f.Variable)
		}
		if fromDefault && ref["transferMethod"] != nil {
			ref = engine.Fields{"transfer_method": ref["transferMethod"], "type": ref["supportFileType"], "upload_file_id": ref["uploadedId"], "url": ref["url"]}
		}
		var err error
		file, err = resolve(ctx, ref, fromDefault)
		if err != nil {
			return engine.File{}, err
		}
	}
	if _, err := engine.NewValue(file); err != nil {
		return engine.File{}, err
	}
	if file.TransferMethod == "tool_file" {
		return file, nil
	}
	allowed := len(f.Types) == 0 || slices.Contains(f.Types, file.Type)
	if !allowed && !slices.Contains(f.Types, "custom") {
		return engine.File{}, engine.ErrType
	}
	if !allowed || file.Type == "custom" {
		normalize := func(s string) string { return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), ".") }
		ext := normalize(file.Extension)
		if ext == "" || !slices.ContainsFunc(f.Extensions, func(e string) bool { return normalize(e) == ext }) {
			return engine.File{}, engine.ErrType
		}
	}
	if file.Type != "image" && len(f.Methods) > 0 && !slices.Contains(f.Methods, file.TransferMethod) {
		return engine.File{}, engine.ErrType
	}
	return file, nil
}

// WorkflowInputs admits only declared tool parameters into the child form.
// System uploads are separate from normal file and file-list parameters.
func WorkflowInputs(ctx context.Context, root engine.Node, configuration, features string, args engine.Fields, resolve InputFileResolver) (InputValues, error) {
	fields, err := startFields(root)
	if err != nil {
		return InputValues{}, err
	}
	var params []struct{ Name string }
	var cfg struct {
		Upload struct {
			Enabled bool
			Image   struct{ Enabled bool }
		} `json:"file_upload"`
	}
	if json.Unmarshal([]byte(configuration), &params) != nil || json.Unmarshal([]byte(features), &cfg) != nil {
		return InputValues{}, engine.ErrType
	}
	rules := map[string]startField{}
	for _, f := range fields {
		rules[f.Variable] = f
	}
	inputs := engine.Fields{}
	files := []any{}
	for _, p := range params {
		f, ok := rules[p.Name]
		raw := args[p.Name]
		if !ok {
			if (cfg.Upload.Enabled || cfg.Upload.Image.Enabled) && raw != nil {
				list, err := (ToolParameter{Type: "system_files"}).cast(raw)
				if err != nil {
					return InputValues{}, err
				}
				files = append(files, list.([]any)...)
			}
			continue
		}
		if f.Type == "file-list" && !f.Required && (raw == nil || raw == "" || blankFileList(raw)) {
			raw = []any{}
		}
		kind := map[string]string{"text-input": "string", "paragraph": "string", "select": "select", "number": "number", "checkbox": "boolean", "file": "file", "file-list": "files", "json_object": "object"}[f.Type]
		if kind == "" {
			return InputValues{}, engine.ErrType
		}
		if raw == nil && f.Type != "file" && f.Type != "file-list" {
			raw = f.Default
		}
		value, err := (ToolParameter{Type: kind}).cast(raw)
		if err != nil {
			return InputValues{}, fmt.Errorf("invalid tool parameter %s", p.Name)
		}
		inputs[p.Name] = value
	}
	out, err := prepareInputs(ctx, fields, inputs, resolve)
	out.Files = files
	return out, err
}

func blankFileList(raw any) bool {
	list, ok := raw.([]any)
	return ok && !slices.ContainsFunc(list, func(item any) bool { return item != nil && item != "" })
}

// SystemFiles validates top-level uploads separately from Start form fields.
func SystemFiles(ctx context.Context, features string, mappings []engine.Fields, resolve InputFileResolver) ([]any, error) {
	var cfg struct {
		Upload struct {
			Enabled    bool
			Max        *int     `json:"number_limits"`
			Types      []string `json:"allowed_file_types"`
			Extensions []string `json:"allowed_file_extensions"`
			Methods    []string `json:"allowed_file_upload_methods"`
		} `json:"file_upload"`
	}
	if features != "" && json.Unmarshal([]byte(features), &cfg) != nil {
		return nil, engine.ErrType
	}
	rules := cfg.Upload
	files := []any{}
	for _, ref := range mappings {
		method, _ := ref["transfer_method"].(string)
		if method == "" {
			continue
		}
		if method == "remote_url" {
			valid := false
			for _, k := range []string{"url", "remote_url", "upload_file_id", "reference", "related_id"} {
				if v, _ := ref[k].(string); v != "" {
					valid = true
					break
				}
			}
			if !valid {
				continue
			}
		}
		if resolve == nil {
			return nil, engine.ErrType
		}
		file, err := resolve(ctx, ref, false)
		if err != nil {
			return nil, err
		}
		if rules.Enabled {
			n := 3
			if rules.Max != nil {
				n = *rules.Max
			}
			if n > 0 && len(files) >= n {
				return nil, fmt.Errorf("Number of files exceeds the maximum limit %d", n)
			}
			kind, _ := ref["type"].(string)
			if kind == "" {
				kind = "custom"
			}
			allowed := len(rules.Types) == 0 || slices.Contains(rules.Types, kind)
			normalize := func(ext string) string { return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".") }
			if file.TransferMethod != "tool_file" && (!allowed && !slices.Contains(rules.Types, "custom") ||
				(!allowed || kind == "custom") && rules.Extensions != nil && !slices.ContainsFunc(rules.Extensions, func(ext string) bool { return normalize(ext) == normalize(file.Extension) }) ||
				len(rules.Methods) > 0 && !slices.Contains(rules.Methods, method)) {
				return nil, fmt.Errorf("File validation failed for file: %s", file.Filename)
			}
		}
		files = append(files, file)
	}
	return files, nil
}

// PrepareLegacyInputs reads the one-key input form entries stored on
// app_model_configs and applies the same type and length checks as Start.
func PrepareLegacyInputs(ctx context.Context, form json.RawMessage, args engine.Fields) (engine.Fields, error) {
	var items []map[string]startField
	if len(form) > 0 && json.Unmarshal(form, &items) != nil {
		return nil, engine.ErrType
	}
	fields := make([]startField, 0, len(items))
	for _, item := range items {
		if len(item) > 1 {
			return nil, engine.ErrType
		}
		for kind, f := range item {
			switch kind {
			case "text-input", "paragraph", "number", "select", "checkbox":
				f.Type = kind
				// The legacy editor's default is client-side only.
				f.Default = nil
				fields = append(fields, f)
			}
		}
	}
	out, err := prepareInputs(ctx, fields, args, nil)
	return out.Inputs, err
}
