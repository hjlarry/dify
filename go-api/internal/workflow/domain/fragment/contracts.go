// Package fragment models the private editing session used by the Studio
// canvas. Generating edits never writes the application draft.
package fragment

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

type Object = map[string]any

// Captured from Dify 1.21.1 FragmentPayload.model_json_schema(),
// services.workflow_generation.fragment._fragment_tools() and its prompts.
// All references resolve within the embedded schema, never over the network.
//
//go:embed contracts.json
var contractsJSON []byte

type toolSpec struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  Object `json:"parameters"`
}
type contractSet struct {
	Request             Object
	Tools               []toolSpec
	Instructions        string
	LookupGuidance      string `json:"lookup_guidance"`
	VariableConfig      Object
	VariableReplacement Object
	validators          map[string]*jsonschema.Schema
}

var contracts = sync.OnceValue(func() *contractSet {
	c := &contractSet{}
	if err := json.Unmarshal(contractsJSON, c); err != nil {
		panic(err)
	}
	c.validators = map[string]*jsonschema.Schema{}
	add := func(key string, spec Object) {
		compiler := jsonschema.NewCompiler()
		compiler.UseLoader(jsonschema.SchemeURLLoader{})
		uri := "urn:dify:fragment:" + key
		if err := compiler.AddResource(uri, spec); err != nil {
			panic(err)
		}
		schema, err := compiler.Compile(uri)
		if err != nil {
			panic(err)
		}
		c.validators[key] = schema
	}
	add("request", c.Request)
	add("variable", c.VariableConfig)
	add("replacement", c.VariableReplacement)
	for _, t := range c.Tools {
		add(t.Name, t.Parameters)
	}
	return c
})

func text(v any) string { s, _ := v.(string); return s }
func obj(v any) Object  { o, _ := v.(Object); return o }
func list(v any) []any  { a, _ := v.([]any); return a }

// jsonText follows the compact UTF-8 wire format of the canvas, including
// literal ampersands, comparison signs and non-ASCII names.
func jsonText(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "null"
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func decode(b []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(dst)
}
