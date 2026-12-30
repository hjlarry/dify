package usecase

import (
	_ "embed"
	"encoding/json"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Verified against the release's product DTOs by reference/inventory.py.
//
//go:embed space_models.json
var modelSchemas []byte

type fieldNames struct {
	input  []string
	output string
}

var productModels, productWireNames = compileProductModels()

func compileProductModels() (map[string]*jsonschema.Schema, map[*jsonschema.Schema]fieldNames) {
	const uri = "urn:dify:knowledge-fs"
	var spec domain.Object
	if err := json.Unmarshal(modelSchemas, &spec); err != nil {
		panic(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(uri, spec); err != nil {
		panic(err)
	}
	schemas := map[string]*jsonschema.Schema{}
	wire := map[*jsonschema.Schema]fieldNames{}
	for key, def := range spec["$defs"].(domain.Object) {
		model := compiler.MustCompile(uri + "#/$defs/" + key)
		props, _ := def.(domain.Object)["properties"].(domain.Object)
		for name, field := range model.Properties {
			prop := props[name].(domain.Object)
			aliases, _ := prop["x-wire-names"].([]any)
			output, _ := prop["x-serialized"].(string)
			if output == "" {
				output = name
			}
			spec := fieldNames{output: output}
			for _, alias := range aliases {
				spec.input = append(spec.input, alias.(string))
			}
			if len(spec.input) == 0 {
				spec.input = []string{name}
			}
			wire[field] = spec
		}
		schemas[key] = model
	}
	return schemas, wire
}

func productResponse(model string, row domain.Object) (domain.Object, error) {
	schema := productModels[model]
	if schema == nil {
		return nil, domain.ErrRetrieval
	}
	v, valid := projectModel(schema, row, 0)
	out, ok := v.(domain.Object)
	if !valid || !ok || schema.Validate(out) != nil {
		return nil, domain.ErrRetrieval
	}
	return out, nil
}

// Resolve aliases only at declared DTO fields. An untyped dictionary (e.g.
// user metadata) stays exactly as supplied, including mixed-case nested keys.
func projectModel(s *jsonschema.Schema, v any, depth int) (any, bool) {
	if depth > 256 {
		return nil, false
	}
	if v == nil {
		return nil, true
	}
	if s.Ref != nil {
		return projectModel(s.Ref, v, depth)
	}
	// The release models represent optional objects and arrays as T | null.
	if len(s.AnyOf) == 2 && s.AnyOf[1].Types != nil && slices.Equal(s.AnyOf[1].Types.ToStrings(), []string{"null"}) {
		return projectModel(s.AnyOf[0], v, depth)
	}
	if len(s.OneOf) > 0 {
		for _, option := range s.OneOf {
			if out, ok := projectModel(option, v, depth+1); ok && option.Validate(out) == nil {
				return out, true
			}
		}
		return nil, false
	}
	switch x := v.(type) {
	case domain.Object:
		if s.Properties == nil {
			return x, true
		}
		out := make(domain.Object, len(s.Properties))
		consumed := 0
		for name, field := range s.Properties {
			names := productWireNames[field].input
			var value any
			var found bool
			for _, k := range names {
				if value, found = x[k]; found {
					consumed++
					break
				}
			}
			if !found {
				if slices.Contains(s.Required, name) {
					return nil, false
				}
				if field.Default != nil {
					value = *field.Default
				}
			}
			item, ok := projectModel(field, value, depth+1)
			if !ok {
				return nil, false
			}
			out[name] = item
		}
		if s.AdditionalProperties == false && consumed != len(x) {
			return nil, false
		}
		return out, true
	case []any:
		if s.Items2020 == nil {
			return x, true
		}
		out := make([]any, len(x))
		for i, item := range x {
			y, ok := projectModel(s.Items2020, item, depth+1)
			if !ok {
				return nil, false
			}
			out[i] = y
		}
		return out, true
	}
	return modelScalar(s, v)
}

func modelScalar(s *jsonschema.Schema, v any) (any, bool) {
	if s.Types == nil {
		return v, true
	}
	names := s.Types.ToStrings()
	if len(names) != 1 {
		return v, true
	}
	switch names[0] {
	case "boolean":
		return pyjson.InputBool(v)
	case "integer", "number":
		switch x := v.(type) {
		case bool:
			if x {
				return 1, true
			}
			return 0, true
		case string:
			if names[0] == "integer" {
				n, err := pyjson.InputInteger(x)
				return n, err == nil
			}
			n, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			return n, err == nil && !math.IsInf(n, 0) && !math.IsNaN(n)
		}
	}
	return v, true
}

// Serialization aliases are independent from accepted input names.
// The untyped leaves in provider parameters keep their original keys.
func serializeModel(s *jsonschema.Schema, v any) any {
	if v == nil {
		return nil
	}
	if s.Ref != nil {
		return serializeModel(s.Ref, v)
	}
	if len(s.AnyOf) == 2 && s.AnyOf[1].Types != nil && slices.Equal(s.AnyOf[1].Types.ToStrings(), []string{"null"}) {
		return serializeModel(s.AnyOf[0], v)
	}
	for _, option := range s.OneOf {
		if option.Validate(v) == nil {
			return serializeModel(option, v)
		}
	}
	switch x := v.(type) {
	case domain.Object:
		if s.Properties == nil {
			return x
		}
		data := domain.Object{}
		for name, field := range s.Properties {
			if value, ok := x[name]; ok && value != nil {
				data[productWireNames[field].output] = serializeModel(field, value)
			}
		}
		return data
	case []any:
		if s.Items2020 == nil {
			return x
		}
		items := make([]any, len(x))
		for i, y := range x {
			items[i] = serializeModel(s.Items2020, y)
		}
		return items
	}
	return v
}
