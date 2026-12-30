package usecase

import (
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// ProductQuery uses the input aliases and defaults of the public DTO,
// then emits the external API's spelling. Repeated fields use the first
// value, matching request.args.to_dict in the two release controllers.
func ProductQuery(model string, raw domain.Object) (map[string]string, error) {
	if model == "" {
		return nil, nil
	}
	row, err := productPayload(model, raw)
	if err != nil {
		return nil, productValidation(model, raw)
	}
	query := make(map[string]string, len(row))
	for key, value := range row {
		switch value.(type) {
		case domain.Object, []any:
			return nil, domain.ErrProductRequest
		}
		query[key] = fmt.Sprint(value)
	}
	return query, nil
}

// Return only paths and stable validation codes, never values, schema
// diagnostics or credential data. Console drops these Service API details.
func productValidation(model string, raw domain.Object) error {
	schema := productModels["KnowledgeFS"+model]
	if schema == nil {
		return domain.ErrProductOperation
	}
	failure := &domain.ProductFailure{Status: 400}
	remaining := maps.Clone(raw)
	add := func(field, reason string) {
		if len(failure.Violations) == 20 {
			return
		}
		if utf8.RuneCountInString(field) > 128 {
			field = string([]rune(field)[:128])
		}
		failure.Violations = append(failure.Violations, domain.Object{"field": []string{field}, "type": reason})
	}
	for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
		f := schema.Properties[name]
		aliases := productWireNames[f].input
		input := aliases[0]
		for _, alias := range aliases {
			if _, ok := remaining[alias]; ok {
				input = alias
				break
			}
		}
		x, ok := remaining[input]
		if !ok {
			if slices.Contains(schema.Required, name) {
				add(input, "missing")
			}
			continue
		}
		delete(remaining, input)
		value, ok := projectModel(f, x, 0)
		if !ok {
			add(input, productInputType(f, x))
			continue
		}
		if err := f.Validate(value); err != nil {
			add(input, productConstraint(err.(*jsonschema.ValidationError), productInputType(f, x)))
		}
	}
	if schema.AdditionalProperties == false {
		for _, key := range slices.Sorted(maps.Keys(remaining)) {
			add(key, "extra_forbidden")
		}
	}
	if len(failure.Violations) == 0 {
		failure.Violations = []domain.Object{{"field": []string{}, "type": "value_error"}}
	}
	return failure
}

func productInputType(f *jsonschema.Schema, value any) string {
	if len(f.AnyOf) > 0 {
		f = f.AnyOf[0]
	}
	if f.Types != nil {
		for _, t := range f.Types.ToStrings() {
			switch t {
			case "integer":
				if _, ok := value.(string); ok {
					return "int_parsing"
				}
				return "int_type"
			case "boolean":
				return "bool_parsing"
			case "string":
				return "string_type"
			case "array":
				return "list_type"
			case "object":
				return "dict_type"
			case "number":
				return "float_parsing"
			}
		}
	}
	return "value_error"
}

func productConstraint(err *jsonschema.ValidationError, fallback string) string {
	switch err.ErrorKind.(type) {
	case *kind.Minimum:
		return "greater_than_equal"
	case *kind.Maximum:
		return "less_than_equal"
	case *kind.MinLength:
		return "string_too_short"
	case *kind.MaxLength:
		return "string_too_long"
	case *kind.MinItems:
		return "too_short"
	case *kind.MaxItems:
		return "too_long"
	case *kind.Pattern:
		return "string_pattern_mismatch"
	case *kind.Const, *kind.Enum:
		return "literal_error"
	}
	for _, cause := range err.Causes {
		if code := productConstraint(cause, ""); code != "" {
			return code
		}
	}
	return fallback
}
