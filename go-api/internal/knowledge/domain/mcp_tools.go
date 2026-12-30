package domain

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The pinned public definitions are also the input constraints for the
// eleven flat, read-only tools. Nothing in a caller's payload sets a schema.
//
//go:embed mcp_tools.json
var knowledgeDefinition []byte

var KnowledgeMCP struct {
	ServerInfo   map[string]string
	Instructions string
	Tools        []json.RawMessage
	Models       map[string]string
}

type knowledgeField struct {
	Type, Pattern                          string
	Enum                                   []string
	Minimum, Maximum, MinLength, MaxLength int
	re                                     *regexp.Regexp
}

type knowledgeSchema struct {
	Required   []string
	Properties map[string]knowledgeField
}

var knowledgeSchemas = map[string]knowledgeSchema{}

func init() {
	if err := json.Unmarshal(knowledgeDefinition, &KnowledgeMCP); err != nil {
		panic(err)
	}
	for _, raw := range KnowledgeMCP.Tools {
		var tool struct {
			Name        string
			InputSchema knowledgeSchema
		}
		if err := json.Unmarshal(raw, &tool); err != nil {
			panic(err)
		}
		for k, f := range tool.InputSchema.Properties {
			if f.Pattern != "" {
				// Python validates Unicode whitespace, including in path segments.
				expr := strings.NewReplacer(`\s`, `\s\p{Z}\x{0085}\v`, `\S`, `[^\s\p{Z}\x{0085}\v]`).Replace(f.Pattern)
				f.re = regexp.MustCompile(expr)
				tool.InputSchema.Properties[k] = f
			}
		}
		knowledgeSchemas[tool.Name] = tool.InputSchema
	}
}

func ValidKnowledgeTool(name string) bool { _, ok := knowledgeSchemas[name]; return ok }

func KnowledgeArguments(name string, raw any) (Object, string) {
	schema := knowledgeSchemas[name]
	fields, ok := raw.(map[string]any)
	if !ok {
		return nil, "input: Input should be a valid dictionary or instance of " + KnowledgeMCP.Models[name]
	}
	values := Object{}
	var issues []string
	keys := slices.Clone(schema.Required)
	for _, key := range []string{"mode", "maxResults", "path", "limit", "kind", "status", "revision", "cursor"} {
		if _, allowed := schema.Properties[key]; allowed && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		value, present := fields[key]
		if !present || value == nil {
			if !slices.Contains(schema.Required, key) {
				continue
			}
			if !present {
				issues = append(issues, key+": Field required")
				continue
			}
		}
		v, issue := schema.Properties[key].validate(value)
		if issue != "" {
			issues = append(issues, key+": "+issue)
		} else {
			values[key] = v
		}
	}
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		if _, ok := schema.Properties[key]; !ok {
			issues = append(issues, key+": Extra inputs are not permitted")
		}
	}
	if len(issues) > 0 {
		return nil, strings.Join(issues, "; ")
	}
	return values, ""
}

func (f knowledgeField) validate(raw any) (any, string) {
	if f.Type == "integer" {
		n, err := knowledgeInt(raw)
		if err != "" {
			return nil, err
		}
		if n < f.Minimum {
			return nil, fmt.Sprintf("Input should be greater than or equal to %d", f.Minimum)
		}
		if f.Maximum > 0 && n > f.Maximum {
			return nil, fmt.Sprintf("Input should be less than or equal to %d", f.Maximum)
		}
		return n, ""
	}
	value, ok := raw.(string)
	if n := len(f.Enum); n > 0 && !slices.Contains(f.Enum, value) {
		return nil, "Input should be '" + strings.Join(f.Enum[:n-1], "', '") + "' or '" + f.Enum[n-1] + "'"
	}
	if !ok {
		return nil, "Input should be a valid string"
	}
	length := utf8.RuneCountInString(value)
	if length < f.MinLength {
		return nil, "String should have at least 1 character"
	}
	if f.MaxLength > 0 && length > f.MaxLength {
		return nil, fmt.Sprintf("String should have at most %d characters", f.MaxLength)
	}
	if f.re != nil && !f.re.MatchString(value) {
		return nil, "String should match pattern '" + f.Pattern + "'"
	}
	return value, ""
}

func knowledgeInt(value any) (int, string) {
	const invalid = "Input should be a valid integer"
	switch v := value.(type) {
	case bool:
		if v {
			return 1, ""
		}
		return 0, ""
	case int:
		return v, ""
	case json.Number:
		if i, err := strconv.Atoi(v.String()); err == nil {
			return i, ""
		}
		if number, err := v.Float64(); err == nil && float64(int(number)) == number {
			return int(number), ""
		}
		return 0, invalid + ", got a number with a fractional part"
	case string:
		s := strings.TrimSpace(v)
		if i, frac, ok := strings.Cut(s, "."); ok && frac != "" && strings.Trim(frac, "0") == "" {
			s = i
		}
		if n, err := strconv.Atoi(s); err == nil {
			return n, ""
		}
		return 0, invalid + ", unable to parse string as an integer"
	}
	return 0, invalid
}
