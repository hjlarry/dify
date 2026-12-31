package domain

import (
	"encoding/json"
	"fmt"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var ErrVariable = errtext.New("The conversation variable was not found for this conversation.")

type Variable struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Kind        engine.Kind     `json:"value_type"`
	Description string          `json:"description"`
	Value       json.RawMessage `json:"value"`
	Created     int64           `json:"created_at"`
	Updated     int64           `json:"updated_at"`
}

// The service API stringifies the value while the workflow consumes typed JSON.
func (v Variable) Public() (Variable, error) {
	v.Kind = v.Kind.Exposed()
	if string(v.Value) == "null" {
		return v, nil
	}
	value, err := engine.DecodeValue(v.Kind, v.Value)
	if err != nil {
		return Variable{}, err
	}
	v.Value, err = json.Marshal(value.Diagnostic())
	return v, err
}

// ChangeValue keeps the DSL id, selector, description and extension fields intact.
func ChangeValue(data string, raw json.RawMessage) (string, error) {
	var current Variable
	if err := json.Unmarshal([]byte(data), &current); err != nil {
		return "", err
	}
	kind := current.Kind.Exposed()
	switch kind {
	case engine.Number, engine.String, engine.Object, engine.Boolean, engine.ArrayString, engine.ArrayNumber, engine.ArrayObject, engine.ArrayBoolean:
	default:
		return "", ErrInvalid
	}
	v, err := engine.DecodeValue(kind, raw)
	if err != nil {
		got := "unknown"
		if actual, e := engine.DecodeValue("", raw); e == nil {
			got = string(actual.Kind())
		}
		return "", identity.Reject(400, "conversation_variable_type_mismatch", fmt.Sprintf("Type mismatch: variable '%s' expects %s, but got %s type", current.Name, kind, got))
	}
	if len(raw) > 200<<10 {
		return "", ErrInvalid
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal([]byte(data), &fields); err != nil {
		return "", err
	}
	fields["value_type"], err = json.Marshal(v.Kind())
	if err != nil {
		return "", err
	}
	fields["value"] = raw
	b, err := json.Marshal(fields)
	return string(b), err
}
