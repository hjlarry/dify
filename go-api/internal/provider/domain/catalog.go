package domain

import (
	"context"
	"slices"
	"strings"
)

type Provider struct {
	ID          ID
	Identifier  string
	Source      string
	Declaration Object
}

func (p Provider) Supports(typ string) bool {
	if typ == "" {
		return true
	}
	kinds, _ := p.Declaration["supported_model_types"].([]any)
	return slices.Contains(kinds, any(typ))
}

func (p Provider) Models() []Object {
	list, _ := p.Declaration["models"].([]any)
	models := make([]Object, 0, len(list))
	for _, raw := range list {
		m, ok := raw.(Object)
		if ok {
			models = append(models, m)
		}
	}
	return models
}

type Field struct {
	Key              string
	Secret, Required bool
	Default          any
	schema           Object // Model provider form rules, including conditional variants.
}

func (p Provider) Fields(model bool) ([]Field, error) {
	key := "provider_credential_schema"
	if model {
		key = "model_credential_schema"
	}
	schema, _ := p.Declaration[key].(Object)
	list, ok := schema["credential_form_schemas"].([]any)
	if !ok {
		return nil, ErrMissing
	}
	fields := make([]Field, 0, len(list))
	for _, entry := range list {
		v, _ := entry.(Object)
		variable, _ := v["variable"].(string)
		kind, _ := v["type"].(string)
		if variable == "" || kind == "" {
			return nil, ErrProtocol
		}
		fields = append(fields, Field{Key: variable, Secret: kind == "secret-input", Required: v["required"] != false, Default: v["default"], schema: v})
	}
	return fields, nil
}

func Secrets(fields []Field) []string {
	var names []string
	for _, f := range fields {
		if f.Secret && !slices.Contains(names, f.Key) {
			names = append(names, f.Key)
		}
	}
	return names
}

// Form fields are the only values an editor may supply or retrieve. The
// invocation path also preserves plugin-managed fields in stored credentials.
func Form(input Credentials, fields []Field, validate bool) (Credentials, error) {
	out := Credentials{}
	for _, f := range fields {
		v, ok := input[f.Key]
		if !ok && validate && f.Default != nil {
			v, ok = f.Default, true
		}
		if validate && f.Required && (!ok || v == nil || v == "") {
			return nil, ErrValidation
		}
		if !ok {
			continue
		}
		if f.Secret && v != nil {
			if _, ok := v.(string); !ok {
				return nil, ErrValidation
			}
		}
		out[f.Key] = v
	}
	return out, nil
}

type Installation struct {
	InstallationID string `json:"installation_id"`
	Plugin         string `json:"plugin_id"`
	Identifier     string `json:"plugin_unique_identifier"`
	Provider       string `json:"provider"`
	Runtime        string `json:"runtime_type"`
	Source         string `json:"source"`
	Version        string `json:"version"`
}

type Catalog interface {
	Providers(context.Context, string) ([]Provider, error)
	ModelInstallations(context.Context, string) ([]Installation, error)
}

func Find(providers []Provider, id ID) (Provider, error) {
	for _, p := range providers {
		if p.ID == id {
			return p, nil
		}
	}
	return Provider{}, ErrMissing
}

func ProviderID(plugin, name string) (ID, error) {
	if !strings.Contains(name, "/") {
		name = plugin + "/" + name
	}
	id, err := ParseID(name)
	if err != nil || id.Plugin != plugin {
		return ID{}, ErrPluginIdentity
	}
	return id, nil
}
