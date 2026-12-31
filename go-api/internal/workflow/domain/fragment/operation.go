package fragment

import (
	"cmp"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

const MaxOperations = 64

type Input struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Source string `json:"source"`
	Output string `json:"output"`
}

type Field struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type Operation struct {
	order    fieldOrder
	Kind     string  `json:"kind"`
	NodeType string  `json:"node_type"`
	Config   Object  `json:"config"`
	Handle   string  `json:"handle"`
	Parent   string  `json:"parent"`
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Target   string  `json:"target"`
	Provider string  `json:"provider"`
	Tool     string  `json:"tool"`
	Prompt   string  `json:"prompt"`
	Code     string  `json:"code"`
	Inputs   []Input `json:"inputs"`
	Fields   []Field `json:"fields"`
	DX       int     `json:"dx"`
	DY       int     `json:"dy"`
}

func EditTool(name string) bool {
	switch name {
	case "emit_operation", "apply_edits", "move_to_container", "replace_variable_reference", "add_variable":
		return true
	}
	return false
}

func defaults(config Object, values Object) {
	for key, value := range values {
		if _, provided := config[key]; !provided {
			config[key] = value
		}
	}
}
func newOperation(kind, id string) Operation {
	return Operation{Kind: kind, ID: id, Handle: "source", Config: Object{}, Inputs: []Input{}, Fields: []Field{}}
}

func parseOperation(input Object) (Operation, error) {
	op := newOperation("", "")
	for _, key := range []string{"dx", "dy"} {
		if n, ok := input[key].(json.Number); ok {
			if f, err := n.Float64(); err == nil && f == float64(int(f)) {
				input[key] = int(f)
			}
		}
	}
	for _, v := range list(input["inputs"]) {
		defaults(obj(v), Object{"output": "text"})
	}
	if err := decode([]byte(jsonText(input)), &op); err != nil {
		return Operation{}, invalidOperation("schema", "value_error")
	}
	return op, nil
}

func invalidOperation(path, problem string) error {
	return errtext.Errorf("Invalid canvas operation (%s): %s.", cmp.Or(path, "schema"), problem)
}

// Model feedback contains only known operation fields and list indexes.
// Unknown argument names and values never enter correction instructions.
func operationError(err error) error {
	var e *jsonschema.ValidationError
	if !errors.As(err, &e) {
		return invalidOperation("", "value_error")
	}
	for len(e.Causes) > 0 {
		e = e.Causes[0]
	}
	path := e.InstanceLocation
	problem := "value_error"
	switch k := e.ErrorKind.(type) {
	case *kind.Required:
		path = append(path, k.Missing[0])
		problem = "missing"
	case *kind.AdditionalProperties:
		problem = "extra_forbidden"
	case *kind.Pattern:
		problem = "string_pattern_mismatch"
	case *kind.Enum:
		problem = "enum"
	case *kind.MinLength:
		problem = "string_too_short"
	case *kind.MaxLength:
		problem = "string_too_long"
	case *kind.MinItems:
		problem = "too_short"
	case *kind.MaxItems, *kind.MaxProperties:
		problem = "too_long"
	case *kind.Minimum:
		problem = "greater_than_equal"
	case *kind.Maximum:
		problem = "less_than_equal"
	case *kind.Type:
		switch k.Want[0] {
		case "object":
			problem = "model_type"
		case "string":
			problem = "string_type"
			if strings.Contains(e.SchemaURL, "#/$defs/Variable") {
				problem = "enum"
			}
		case "array":
			problem = "list_type"
		case "integer":
			problem = "int_type"
		}
	}
	allowed := contracts().validators["emit_operation"].Properties
	var safe []string
	for _, key := range path {
		if _, err := strconv.Atoi(key); err == nil || allowed[key] != nil {
			safe = append(safe, key)
		}
	}
	return invalidOperation(strings.Join(safe, "."), problem)
}

func Arguments(name, raw string) (Object, error) {
	schema := contracts().validators[name]
	if schema == nil || name == "request" || name == "variable" || name == "replacement" {
		return nil, invalidOperation("", "unknown_tool")
	}
	var input any
	if !json.Valid([]byte(raw)) || decode([]byte(raw), &input) != nil {
		return nil, invalidOperation("", "json_invalid")
	}
	if err := schema.Validate(input); err != nil {
		return nil, operationError(err)
	}
	args := obj(input)
	for k, field := range schema.Properties {
		if field.Default != nil {
			if _, exists := args[k]; !exists {
				args[k] = *field.Default
			}
		}
	}
	return args, nil
}

func Operations(name, raw string) ([]Operation, error) {
	if !EditTool(name) {
		return nil, invalidOperation("", "unknown_tool")
	}
	args, err := Arguments(name, raw)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	order, err := readOrder(d)
	if err != nil {
		return nil, invalidOperation("", "json_invalid")
	}
	id := text(args["id"])
	op := newOperation(name, id)
	switch name {
	case "apply_edits":
		var group []Operation
		for i, v := range list(args["operations"]) {
			next, err := parseOperation(obj(v))
			if err != nil {
				return nil, err
			}
			next.order = order.fields["operations"].item(i).fields["config"]
			group = append(group, next)
		}
		return group, nil
	case "move_to_container":
		op.Parent = text(args["parent"])
	case "replace_variable_reference", "add_variable":
		delete(args, "id")
		op.Config = args
		if name == "add_variable" {
			switch args["scope"] {
			case "conversation":
				op.ID = "conversation"
			case "environment":
				op.ID = "env"
			}
			if op.ID == "" {
				return nil, invalidOperation("id", "string_too_short")
			}
		}
	default:
		op, err = parseOperation(args)
		op.order = order.fields["config"]
		if err != nil {
			return nil, err
		}
	}
	return []Operation{op}, nil
}
