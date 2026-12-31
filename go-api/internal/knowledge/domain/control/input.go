package control

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// The reference inventory verifies these definitions against the release's
// input classes. Compile lazily so ordinary product requests pay no cost.
//
//go:embed inputs.json
var inputModels []byte

var inputSchemas = sync.OnceValue(func() map[string]*jsonschema.Schema {
	const uri = "urn:dify:knowledge-fs-control"
	var spec Record
	if err := json.Unmarshal(inputModels, &spec); err != nil {
		panic(err)
	}
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	if err := compiler.AddResource(uri, spec); err != nil {
		panic(err)
	}
	out := map[string]*jsonschema.Schema{}
	for name := range spec["$defs"].(Record) {
		out[name] = compiler.MustCompile(uri + "#/$defs/" + name)
	}
	// Legacy task expiry is the sole timestamp that may lack a timezone.
	// Its decoder retains that distinction for the quarantine evidence.
	for _, s := range out["LegacyTaskInventoryInput"].Properties["expires_at"].AnyOf {
		s.Format = nil
	}
	return out
})

var errInvalidInput = errors.New("invalid KnowledgeFS control input")

func ParseInput[T any](raw []byte) (T, error) {
	var item T
	model := inputSchemas()[reflect.TypeFor[T]().Name()]
	if model == nil || !utf8.Valid(raw) || !json.Valid(raw) {
		return item, errInvalidInput
	}
	var v Record
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&v) != nil || v == nil {
		return item, errInvalidInput
	}
	normalize(model, v)
	if model.Validate(v) != nil {
		return item, errInvalidInput
	}
	canonical, err := json.Marshal(v)
	if err != nil || json.Unmarshal(canonical, &item) != nil {
		return item, errInvalidInput
	}
	if checker, ok := any(&item).(interface{ validate() error }); ok {
		if err := checker.validate(); err != nil {
			return item, err
		}
	}
	return item, nil
}

// Apply Pydantic scalar coercion only to fields declared by the schema.
// Never interpret credentials or arbitrary evidence as numbers or UUIDs.
func normalize(s *jsonschema.Schema, v any) any {
	if s == nil || v == nil {
		return v
	}
	if s.Ref != nil {
		return normalize(s.Ref, v)
	}
	for _, branch := range s.AnyOf {
		v = normalize(branch, v)
	}
	switch x := v.(type) {
	case Record:
		for k, val := range x {
			x[k] = normalize(s.Properties[k], val)
		}
	case []any:
		for i, val := range x {
			x[i] = normalize(s.Items2020, val)
		}
	case string:
		if s.Format != nil && s.Format.Name == "date-time" {
			if stamp, err := time.Parse(time.RFC3339Nano, x); err == nil {
				layout := "2006-01-02T15:04:05"
				stamp = stamp.Truncate(time.Microsecond)
				if stamp.Nanosecond() != 0 {
					layout += ".000000"
				}
				return stamp.Format(layout + "Z07:00")
			}
		}
		if s.Format != nil && s.Format.Name == "uuid" {
			if id, err := uuid.Parse(x); err == nil {
				return id.String()
			}
		}
	}
	if s.Types == nil {
		return v
	}
	switch names := s.Types.ToStrings(); names[0] {
	case "boolean":
		if b, ok := pyjson.InputBool(v); ok {
			return b
		}
	case "integer":
		switch x := v.(type) {
		case string:
			if n, err := pyjson.InputInteger(x); err == nil {
				return n
			}
		case bool:
			if x {
				return 1
			}
			return 0
		case json.Number:
			if _, err := x.Int64(); err != nil {
				if n, err := x.Float64(); err == nil && math.Trunc(n) == n {
					return json.Number(strconv.FormatFloat(n, 'f', 0, 64))
				}
			}
		}
	}
	return v
}
