package connection

import (
	"errors"
	"fmt"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

var ErrCredentials = errors.New("invalid connection credentials")

func translated(raw any) provider.Object {
	text, _ := raw.(provider.Object)
	if text == nil {
		return nil
	}
	out := provider.Object{"en_US": text["en_US"]}
	for _, key := range []string{"zh_Hans", "pt_BR", "ja_JP"} {
		v, _ := text[key].(string)
		if v == "" {
			v, _ = text["en_US"].(string)
		}
		out[key] = v
	}
	return out
}

// KeySchema allowlists the public form. Do not copy arbitrary plugin metadata
// or a secret default into a response, or mutate the cached declaration.
func KeySchema(tool provider.ToolProvider) ([]provider.Object, error) {
	fields, err := tool.Fields("api-key")
	if err != nil {
		return nil, ErrConfiguration
	}
	schema := tool.Schema("api-key")
	out := make([]provider.Object, 0, len(fields))
	for i, f := range fields {
		data := schema[i].(provider.Object)
		if data["multiple"] == true {
			return nil, ErrConfiguration
		}
		value := f.Default
		switch data["type"] {
		case "secret-input":
			value = nil
		case "text-input", "select", "boolean":
		default:
			return nil, ErrConfiguration
		}
		var options []provider.Object
		if raw, ok := data["options"].([]any); ok {
			options = make([]provider.Object, 0, len(raw))
			for _, o := range raw {
				opt, _ := o.(provider.Object)
				options = append(options, provider.Object{"value": opt["value"], "label": translated(opt["label"])})
			}
		}
		out = append(out, provider.Object{"name": f.Key, "type": data["type"], "scope": data["scope"], "required": f.Required, "default": value, "options": options, "multiple": false, "label": translated(data["label"]), "help": translated(data["help"]), "url": data["url"], "placeholder": translated(data["placeholder"])})
	}
	return out, nil
}

// API keys are complete replacements. Optional null values receive defaults
// just like omitted fields. A masked secret must never replace a real key.
func NormalizeKey(tool provider.ToolProvider, raw provider.Credentials) (provider.Credentials, error) {
	fields, err := tool.Fields("api-key")
	if err != nil {
		return nil, ErrConfiguration
	}
	out := provider.Credentials{}
	schema := tool.Schema("api-key")
	for i, f := range fields {
		data := schema[i].(provider.Object)
		value, exists := raw[f.Key]
		if f.Required && (value == nil || value == "") {
			return nil, ErrCredentials
		}
		if value == nil && f.Default != nil {
			value = f.Default
			if data["type"] != "boolean" {
				if b, ok := value.(bool); ok {
					if b {
						value = "True"
					} else {
						value = "False"
					}
				} else {
					value = fmt.Sprint(value)
				}
			}
		}
		if value != nil {
			switch data["type"] {
			case "boolean":
				if _, ok := value.(bool); !ok {
					return nil, ErrCredentials
				}
			case "text-input", "select", "secret-input":
				s, ok := value.(string)
				if !ok || f.Secret && s != "" && strings.Trim(s, "*") == "" {
					return nil, ErrCredentials
				}
				if data["type"] == "select" && raw[f.Key] != nil {
					opts, _ := data["options"].([]any)
					found := false
					for _, o := range opts {
						opt, _ := o.(provider.Object)
						if opt["value"] == s {
							found = true
							break
						}
					}
					if !found {
						return nil, ErrCredentials
					}
				}
			default:
				return nil, ErrConfiguration
			}
		}
		if exists || value != nil {
			out[f.Key] = value
		}
	}
	for key := range raw {
		if _, ok := out[key]; !ok {
			return nil, ErrCredentials
		}
	}
	return out, nil
}
