package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var formID = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,19}$`)

// RenderForm freezes options and defaults at the instant of the pause. The
// submitter cannot change either by changing variables while the form is open.
func RenderForm(in engine.Invocation, now time.Time) (domain.FormDefinition, time.Time, error) {
	var cfg struct {
		Content string              `json:"form_content"`
		Inputs  []domain.FormInput  `json:"inputs"`
		Actions []domain.FormAction `json:"user_actions"`
		Timeout int                 `json:"timeout"`
		Unit    string              `json:"timeout_unit"`
	}
	cfg.Timeout = 36
	cfg.Unit = "hour"
	var d domain.FormDefinition
	invalid := func() (domain.FormDefinition, time.Time, error) {
		return domain.FormDefinition{}, time.Time{}, domain.ErrFormData
	}
	if in.Node.Type != "human-input" || in.Node.Version != "1" || in.Node.Decode(&cfg) != nil || cfg.Timeout < 0 {
		return invalid()
	}
	unit := time.Hour
	switch cfg.Unit {
	case "hour":
	case "day":
		unit *= 24
	default:
		return invalid()
	}
	if int64(cfg.Timeout) > int64((1<<63-1)/unit) {
		return invalid()
	}
	expires := now.UTC().Add(time.Duration(cfg.Timeout) * unit)
	parts := in.Variables.Render(cfg.Content)
	if parts.Sensitive() {
		return invalid()
	}
	d = domain.FormDefinition{Content: cfg.Content, Title: in.Node.Title, Rendered: parts.Markdown(), Defaults: engine.Fields{}, Expiration: expires.Format("2006-01-02T15:04:05.999999"), Inputs: []domain.FormInput{}, Actions: []domain.FormAction{}}
	names := map[string]bool{}
	for _, f := range cfg.Inputs {
		if f.Name == "" || strings.HasPrefix(f.Name, "__") || names[f.Name] {
			return invalid()
		}
		names[f.Name] = true
		switch f.Type {
		case "paragraph":
			if def := f.Default; def != nil {
				if def.Selector == nil {
					def.Selector = []string{}
				}
				switch def.Type {
				case "variable":
					if len(def.Selector) < 2 {
						return invalid()
					}
					if v, ok := in.Variables.Get(def.Selector); ok {
						if v.Sensitive() {
							return invalid()
						}
						d.Defaults[f.Name] = v.Raw()
					}
				case "constant":
				default:
					return invalid()
				}
			}
		case "select":
			opt := f.Options
			if opt == nil {
				return invalid()
			}
			if opt.Type == "variable" {
				v, err := in.Variables.Require(opt.Selector, engine.ArrayString)
				if err != nil {
					return invalid()
				}
				opt.Value = []string{}
				for _, s := range v.Raw().([]any) {
					opt.Value = append(opt.Value, s.(string))
				}
				opt.Type = "constant"
			}
			if opt.Type != "constant" {
				return invalid()
			}
			opt.Selector = []string{}
			if opt.Value == nil {
				opt.Value = []string{}
			}
		case "file", "file-list":
			if f.Limit < 0 || slices.Contains(f.Types, "custom") && len(f.Extensions) == 0 {
				return invalid()
			}
			for _, m := range f.Methods {
				if m != "local_file" && m != "remote_url" {
					return invalid()
				}
			}
		default:
			return invalid()
		}
		d.Inputs = append(d.Inputs, f)
	}
	clear(names)
	for _, a := range cfg.Actions {
		if !formID.MatchString(a.ID) || a.ID == "__timeout" || names[a.ID] || len([]rune(a.Title)) > 100 {
			return invalid()
		}
		names[a.ID] = true
		if a.Style == "" {
			a.Style = "default"
		}
		switch a.Style {
		case "default", "primary", "accent", "ghost":
		default:
			return invalid()
		}
		d.Actions = append(d.Actions, a)
	}
	return d, expires, nil
}

func NormalizeSubmission(ctx context.Context, d domain.FormDefinition, action string, data engine.Fields, service bool, resolve InputFileResolver) (engine.Fields, error) {
	if action == "" || action == "__timeout" || !slices.ContainsFunc(d.Actions, func(a domain.FormAction) bool { return a.ID == action }) {
		return nil, fmt.Errorf("%w: Invalid action: %s", domain.ErrFormData, action)
	}
	missing := []string{}
	out := engine.Fields{}
	for _, f := range d.Inputs {
		v, ok := data[f.Name]
		if !ok {
			missing = append(missing, f.Name)
			continue
		}
		invalid := func() error {
			return fmt.Errorf("%w: Invalid value for %s input '%s'", domain.ErrFormData, f.Type, f.Name)
		}
		switch f.Type {
		case "paragraph":
			if _, ok := v.(string); !ok && !service {
				return nil, fmt.Errorf("%w: expected string", invalid())
			}
			if _, err := engine.NewValue(v); err != nil {
				return nil, invalid()
			}
		case "select":
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("%w: expected string", invalid())
			}
			if f.Options == nil || f.Options.Type != "constant" || !slices.Contains(f.Options.Value, s) {
				return nil, fmt.Errorf("%w: %s", invalid(), s)
			}
		case "file", "file-list":
			items := []any{v}
			if f.Type == "file-list" {
				items, ok = v.([]any)
				if !ok || f.Limit > 0 && len(items) > f.Limit {
					return nil, invalid()
				}
			}
			files := make([]engine.File, 0, len(items))
			field := startField{Variable: f.Name, Types: f.Types, Extensions: f.Extensions, Methods: f.Methods}
			for _, item := range items {
				ref, ok := item.(engine.Fields)
				if !ok || ref["transfer_method"] != "local_file" && ref["transfer_method"] != "remote_url" {
					return nil, invalid()
				}
				file, err := field.file(ctx, ref, false, resolve)
				if err != nil || file.TransferMethod != ref["transfer_method"] || len(f.Methods) > 0 && !slices.Contains(f.Methods, file.TransferMethod) {
					return nil, invalid()
				}
				files = append(files, file)
			}
			v = files
			if f.Type == "file" {
				v = files[0]
			}
		default:
			return nil, domain.ErrFormData
		}
		out[f.Name] = v
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: Missing required inputs: %s", domain.ErrFormData, strings.Join(missing, ", "))
	}
	if len(out) != len(data) {
		return nil, domain.ErrFormData
	}
	return out, nil
}

// RestoreForm only decodes file identities in fields declared as files.
func RestoreForm(row domain.FormRecord) (Form, error) {
	form := Form{ID: row.ID, NodeID: row.Node, Content: row.Definition.Rendered, Status: row.Status, Action: row.Action, Data: engine.Fields{}}
	if row.Status != "submitted" {
		return form, nil
	}
	for _, f := range row.Definition.Inputs {
		raw, ok := row.Data[f.Name]
		if !ok {
			return Form{}, domain.ErrFormData
		}
		switch f.Type {
		case "file", "file-list":
			b, err := json.Marshal(raw)
			if err != nil {
				return Form{}, err
			}
			if f.Type == "file" {
				var file engine.File
				if err = json.Unmarshal(b, &file); err != nil {
					return Form{}, err
				}
				raw = file
			} else {
				var files []engine.File
				if err = json.Unmarshal(b, &files); err != nil {
					return Form{}, err
				}
				raw = files
			}
		}
		form.Data[f.Name] = raw
	}
	return form, nil
}
