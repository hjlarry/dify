package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

const Mask = "********************"

type Variable struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Type        string   `json:"value_type"`
	Value       any      `json:"value"`
	Selector    []string `json:"selector,omitempty"`
}

var (
	ErrMaskedSecret  = Invalid("Masked secret must reference an existing secret.")
	ErrNoEnvironment = identity.Reject(404, "env_variable_not_found", "The draft has no environment variable with this id.")
)

type PatchVariables struct {
	Strict  bool       `json:"-"`
	Upserts []Variable `json:"environment_variables"`
	Deleted []string   `json:"deleted_environment_variable_ids"`
}

func Invalid(reason string) error { return identity.Reject(400, "invalid_param", reason) }

func (p PatchVariables) Validate() error {
	seen := map[string]bool{}
	for _, v := range p.Upserts {
		if strings.TrimSpace(v.ID) == "" {
			return Invalid("patched environment variables require an id")
		}
		if seen[v.ID] {
			return Invalid("patched environment variable ids must be unique")
		}
		seen[v.ID] = true
	}
	removed := map[string]bool{}
	for _, id := range p.Deleted {
		if strings.TrimSpace(id) == "" {
			return Invalid("deleted environment variable ids must not be empty")
		}
		if removed[id] {
			return Invalid("deleted environment variable ids must be unique")
		}
		if seen[id] {
			return Invalid("an environment variable cannot be upserted and deleted in the same patch")
		}
		removed[id] = true
	}
	return nil
}

// Normalize gives saved variables and editor writes the same type checks and namespace.
func (v *Variable) Normalize(group string) error {
	if v.ID == "" {
		v.ID = uuid.NewString()
	}
	if v.Name == "" {
		return Invalid("missing name")
	}
	if v.Value == nil {
		return Invalid("missing value")
	}
	if group == "conversation" && utf8.RuneCountInString(v.Description) > 255 {
		return Invalid(fmt.Sprintf("description of variable '%s' is too long (max 255 characters)", v.Name))
	}
	v.Selector = []string{group, v.Name}
	valid := false
	switch v.Type {
	case "number", "integer", "float":
		number, ok := v.Value.(json.Number)
		if ok {
			actual := "integer"
			if strings.ContainsAny(number.String(), ".Ee") {
				actual = "float"
			}
			valid = v.Type == "number" || v.Type == actual
			v.Type = actual
		}
	case "string":
		_, valid = v.Value.(string)
	case "secret":
		_, valid = v.Value.(string)
		valid = valid && group == "env"
	case "object":
		_, valid = v.Value.(map[string]any)
	case "boolean":
		_, valid = v.Value.(bool)
	case "llm":
		llm, _ := v.Value.(map[string]any)
		provider, _ := llm["provider"].(string)
		name, _ := llm["name"].(string)
		valid = group == "env" && strings.TrimSpace(name) != "" && strings.TrimSpace(provider) != "" && (llm["mode"] == "chat" || llm["mode"] == "completion")
		for k := range llm {
			switch k {
			case "provider", "name", "mode":
			case "completion_params":
				if llm[k] != nil {
					if _, ok := llm[k].(map[string]any); !ok {
						valid = false
					}
				}
			default:
				valid = false
			}
		}
	case "array[string]", "array[number]", "array[object]", "array[boolean]":
		list, ok := v.Value.([]any)
		valid = ok
		for _, item := range list {
			part := Variable{Name: v.Name, ID: v.ID, Type: v.Type[6 : len(v.Type)-1], Value: item}
			if err := part.Normalize(group); err != nil {
				return err
			}
		}
	}
	if !valid {
		return Invalid("invalid value for variable '" + v.Name + "' of type " + v.Type)
	}
	return nil
}

// Variables preserves editor order. PostgreSQL stores an object keyed by name
// but variables are renamed, merged and deleted by stable ID.
type Variables []Variable

func ParseVariables(raw string) (Variables, error) {
	vars := Variables{}
	if raw == "" {
		return vars, nil
	}
	if !json.Valid([]byte(raw)) {
		return nil, Invalid("Invalid stored workflow variables.")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return nil, Invalid("Invalid stored workflow variables.")
	}
	for dec.More() {
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		var v Variable
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		vars = append(vars, v)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return vars, nil
}

func (vars Variables) Serialize() (string, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	names := map[string]bool{}
	for i, v := range vars {
		if names[v.Name] {
			return "", Invalid("Variable names must be unique.")
		}
		names[v.Name] = true
		if i > 0 {
			b.WriteByte(',')
		}
		name, _ := json.Marshal(v.Name)
		raw, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		b.Write(name)
		b.WriteByte(':')
		b.Write(raw)
	}
	b.WriteByte('}')
	return b.String(), nil
}

func (vars Variables) Public() Variables {
	result := make(Variables, 0, len(vars))
	for _, v := range vars {
		v.Selector = nil
		switch v.Type {
		case "secret":
			v.Value = Mask
		case "integer", "float":
			v.Type = "number"
		}
		result = append(result, v)
	}
	return result
}

func (vars Variables) Conversation() (string, error) {
	for i := range vars {
		if err := vars[i].Normalize("conversation"); err != nil {
			return "", err
		}
	}
	return vars.Serialize()
}

func (vars Variables) Merge(patch PatchVariables, encrypt func(string) (string, error)) (Variables, error) {
	if err := patch.Validate(); err != nil {
		return nil, err
	}
	updated := map[string]Variable{}
	current := map[string]Variable{}
	removed := map[string]bool{}
	for _, v := range vars {
		current[v.ID] = v
	}
	for _, id := range patch.Deleted {
		if _, ok := current[id]; !ok && patch.Strict {
			return nil, ErrNoEnvironment
		}
		removed[id] = true
	}
	for _, v := range patch.Upserts {
		if patch.Strict {
			// Check both client placeholders against the locked draft. The
			// legacy hidden sentinel always keeps the original secret type.
			if v.Value == Mask && v.Type != "secret" {
				return nil, identity.Reject(400, "secret_mask_not_secret", "The value is the masked secret placeholder, which only a secret value_type can keep.")
			}
			if v.Value == "[__HIDDEN__]" {
				v.Type = "secret"
			}
		}
		if err := v.Normalize("env"); err != nil {
			return nil, err
		}
		if v.Type == "secret" {
			value := v.Value.(string)
			if value == Mask || value == "[__HIDDEN__]" {
				old, ok := current[v.ID]
				if !ok || old.Type != "secret" {
					return nil, ErrMaskedSecret
				}
				v.Value = old.Value
			} else {
				encrypted, err := encrypt(value)
				if err != nil {
					return nil, err
				}
				v.Value = encrypted
			}
		}
		updated[v.ID] = v
	}
	result := Variables{}
	for _, old := range vars {
		if removed[old.ID] {
			continue
		}
		if v, ok := updated[old.ID]; ok {
			result = append(result, v)
		} else {
			result = append(result, old)
		}
	}
	for _, v := range patch.Upserts {
		if _, exists := current[v.ID]; !exists {
			result = append(result, updated[v.ID])
		}
	}
	names := map[string]bool{}
	for _, v := range result {
		if names[v.Name] {
			return nil, Invalid("Environment variable names must be unique.")
		}
		names[v.Name] = true
	}
	return result, nil
}
