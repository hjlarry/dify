package usecase

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Verified against the release's product DTOs by reference/inventory.py.
//
//go:embed space_responses.json
var responseSchemas []byte

var productResponses, productWireNames = compileProductResponses()

func compileProductResponses() (map[string]*jsonschema.Schema, map[*jsonschema.Schema][]string) {
	const uri = "urn:dify:knowledge-fs"
	var spec domain.Object
	if err := json.Unmarshal(responseSchemas, &spec); err != nil {
		panic(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(uri, spec); err != nil {
		panic(err)
	}
	schemas := map[string]*jsonschema.Schema{}
	wire := map[*jsonschema.Schema][]string{}
	for key, def := range spec["$defs"].(domain.Object) {
		model := compiler.MustCompile(uri + "#/$defs/" + key)
		props, _ := def.(domain.Object)["properties"].(domain.Object)
		for name, field := range model.Properties {
			aliases, _ := props[name].(domain.Object)["x-wire-names"].([]any)
			for _, alias := range aliases {
				wire[field] = append(wire[field], alias.(string))
			}
		}
		if strings.HasSuffix(key, "Response") {
			schemas[key] = model
		}
	}
	return schemas, wire
}

func productResponse(model string, row domain.Object) (domain.Object, error) {
	schema := productResponses[model]
	if schema == nil {
		return nil, domain.ErrRetrieval
	}
	v, valid := projectResponse(schema, row, 0)
	out, ok := v.(domain.Object)
	if !valid || !ok || schema.Validate(out) != nil {
		return nil, domain.ErrRetrieval
	}
	return out, nil
}

// Resolve aliases only at declared DTO fields. An untyped dictionary (e.g.
// user metadata) stays exactly as supplied, including mixed-case nested keys.
func projectResponse(s *jsonschema.Schema, v any, depth int) (any, bool) {
	if depth > 256 {
		return nil, false
	}
	if v == nil {
		return nil, true
	}
	if s.Ref != nil {
		return projectResponse(s.Ref, v, depth)
	}
	// The release models represent optional objects and arrays as T | null.
	if len(s.AnyOf) == 2 && s.AnyOf[1].Types != nil && slices.Equal(s.AnyOf[1].Types.ToStrings(), []string{"null"}) {
		return projectResponse(s.AnyOf[0], v, depth)
	}
	switch x := v.(type) {
	case domain.Object:
		if s.Properties == nil {
			return x, true
		}
		out := make(domain.Object, len(s.Properties))
		consumed := 0
		for name, field := range s.Properties {
			names := productWireNames[field]
			if len(names) == 0 {
				names = []string{name}
			}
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
			item, ok := projectResponse(field, value, depth+1)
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
			y, ok := projectResponse(s.Items2020, item, depth+1)
			if !ok {
				return nil, false
			}
			out[i] = y
		}
		return out, true
	}
	return v, true
}
