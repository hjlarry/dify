// Package generation implements the model-facing part of workflow authoring.
package generation

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

func RulePrompt(task string, noVariables bool) string {
	template := rule
	if noVariables {
		template = nodeRule
	}
	return strings.ReplaceAll(template, "{{TASK_DESCRIPTION}}", task)
}

func VariablePrompt(text string) string { return strings.ReplaceAll(variables, "{{INPUT_TEXT}}", text) }
func OpenerPrompt(task, text string) string {
	return strings.NewReplacer("{{TASK_DESCRIPTION}}", task, "{{INPUT_TEXT}}", text).Replace(opener)
}

// The editor accepts quoted names embedded in a sentence or in a JSON array.
var quotedName = regexp.MustCompile(`"[\s\p{Z}]*([^"]+)[\s\p{Z}]*"`)

func VariableNames(text string) []string {
	names := []string{}
	for _, match := range quotedName.FindAllStringSubmatch(text, -1) {
		names = append(names, match[1])
	}
	return names
}

func CodePrompt(task, lang string) string {
	template := javascriptCode
	if lang == "python" {
		template = pythonCode
	}
	return strings.NewReplacer("{{INSTRUCTION}}", task, "{{CODE_LANGUAGE}}", lang).Replace(template)
}

// StructuredOutput retains property order. A repair pass accepts Markdown
// fences and flow-style objects with single quotes or trailing commas.
func StructuredOutput(raw string) (string, bool) {
	value, ok := modelJSON(raw, false)
	if !ok {
		return "", false
	}
	ordered, _ := pyjson.Ordered(value, "")
	var out bytes.Buffer
	if json.Indent(&out, []byte(ordered), "", "  ") != nil {
		return "", false
	}
	return out.String(), true
}

func modelJSON(raw string, objectOnly bool) (string, bool) {
	raw = strings.TrimSpace(raw)
	if !objectOnly && json.Valid([]byte(raw)) {
		return raw, raw[0] == '{' || raw[0] == '['
	}
	start := strings.IndexByte(raw, '{')
	if !objectOnly {
		if i := strings.IndexByte(raw, '['); i >= 0 && (start < 0 || i < start) {
			start = i
		}
	}
	if start < 0 {
		return "", false
	}
	end := byte('}')
	if raw[start] == '[' {
		end = ']'
	}
	last := strings.LastIndexByte(raw, end)
	if last < start {
		return "", false
	}
	text := raw[start : last+1]
	if json.Valid([]byte(text)) {
		return text, true
	}
	var data yaml.Node
	if yaml.Unmarshal([]byte(text), &data) != nil || len(data.Content) != 1 {
		return "", false
	}
	var out bytes.Buffer
	if !writeJSON(&out, data.Content[0], 0) || !json.Valid(out.Bytes()) {
		return "", false
	}
	return out.String(), true
}

// Convert only JSON-shaped values. Do not expand YAML aliases or merge
// keys in a model response, or allow it to choose an arbitrary tag.
func writeJSON(out *bytes.Buffer, n *yaml.Node, depth int) bool {
	if depth > 128 || n.Anchor != "" || n.Style&yaml.TaggedStyle != 0 {
		return false
	}
	switch n.Kind {
	case yaml.SequenceNode, yaml.MappingNode:
		mapping := n.Kind == yaml.MappingNode
		if mapping {
			out.WriteByte('{')
		} else {
			out.WriteByte('[')
		}
		for i, item := range n.Content {
			if i != 0 {
				if mapping && i%2 == 1 {
					out.WriteByte(':')
				} else {
					out.WriteByte(',')
				}
			}
			if mapping && i%2 == 0 && item.Kind != yaml.ScalarNode {
				return false
			}
			if !writeJSON(out, item, depth+1) {
				return false
			}
		}
		if mapping {
			out.WriteByte('}')
		} else {
			out.WriteByte(']')
		}
	case yaml.ScalarNode:
		var v any
		switch n.ShortTag() {
		case "!!null", "!!bool", "!!int", "!!float":
			if n.Decode(&v) != nil {
				return false
			}
		case "!!str", "!!timestamp":
			v = n.Value
		default:
			return false
		}
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		out.Write(b)
	default:
		return false
	}
	return true
}

// ResultObject accepts fenced model output and selects the first object
// from an array, as the structured-output plugin contract requires.
func ResultObject(raw string) Object {
	text, ok := modelJSON(raw, false)
	if !ok {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil
	}
	switch v := value.(type) {
	case Object:
		return v
	case []any:
		for _, item := range v {
			if o, ok := item.(Object); ok {
				return o
			}
		}
		return Object{}
	}
	return nil
}
