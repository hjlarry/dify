package transport

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// These public contracts and the CLI guide are checked against Dify 1.21.1
// by the same offline reference test as openapi.json.
//
//go:embed open_mcp.json
var mcpSource []byte

var mcpGuide struct {
	Instructions string
	Tools        []json.RawMessage
	Skill        struct {
		Name  string
		Files []guideFile
	}
	Upload, Folder map[string]any
	Properties     map[string]map[string]any
}

type guideFile struct {
	Path       string `json:"path"`
	Text       string `json:"text"`
	Executable bool   `json:"executable"`
}

func init() {
	if err := json.Unmarshal(mcpSource, &mcpGuide); err != nil {
		panic(err)
	}
}

// Discovery is intentionally anonymous. Only the prefix is used to hide
// incompatible operations. The registered handler authenticates every call.
type mcpCatalog map[string]openOperation

func (o *OpenAPI) callableOps(token string) mcpCatalog {
	catalog := make(mcpCatalog, len(o.ops))
	for name, op := range o.ops {
		if op.Internal || op.Deprecated || name == "run.console_app.chat" || name == "switch.workspace" {
			continue
		}
		switch {
		case strings.HasPrefix(token, "sk-") && !op.policy.Resource,
			strings.HasPrefix(token, "dpat_") && !op.policy.Personal,
			strings.HasPrefix(token, "dfoe_") && !op.policy.External:
			continue
		}
		catalog[name] = op
	}
	return catalog
}

var searchWord = regexp.MustCompile(`[\p{L}\p{N}]+`)

func searchWords(text string) map[string]bool {
	words := map[string]bool{}
	for _, word := range searchWord.FindAllString(strings.ToLower(text), -1) {
		switch {
		case strings.HasSuffix(word, "ies"):
			word = strings.TrimSuffix(word, "ies") + "y"
		case !strings.HasSuffix(word, "ss"):
			word = strings.TrimSuffix(word, "s")
		}
		if word != "" {
			words[word] = true
		}
	}
	return words
}

func matchWord(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return utf8.RuneCountInString(a) >= 4 && strings.HasPrefix(b, a)
}

func (catalog mcpCatalog) find(query string, offset int) map[string]any {
	words := searchWords(query)
	scores := map[string]int{}
	matched := []string{}
	for name, op := range catalog {
		if len(words) > 0 {
			target := searchWords(name + " " + op.Summary)
			for word := range words {
				for other := range target {
					if matchWord(word, other) {
						scores[name]++
						break
					}
				}
			}
			if scores[name] == 0 {
				continue
			}
		}
		matched = append(matched, name)
	}
	slices.SortFunc(matched, func(a, b string) int {
		return cmp.Or(cmp.Compare(scores[b], scores[a]), strings.Compare(a, b))
	})
	const pageSize = 20
	offset = min(offset, len(matched))
	end := min(offset+pageSize, len(matched))
	ops := []map[string]any{}
	for _, name := range matched[offset:end] {
		ops = append(ops, catalog[name].brief(name))
	}
	page := map[string]any{"total": len(matched), "ops": ops}
	if end < len(matched) {
		page["next_offset"] = end
	}
	return page
}

func (op openOperation) brief(name string) map[string]any {
	return map[string]any{"op": name, "summary": op.Summary, "effect": op.Effect, "tool": "dify_" + op.Effect}
}

// Build a fresh description so MCP-only rewrites never mutate the CLI catalog.
func (op openOperation) describe(name string) map[string]any {
	var entry struct {
		Input    map[string]any
		Examples []map[string]any
	}
	if err := json.Unmarshal(op.definition, &entry); err != nil {
		panic(err)
	}
	schema, _ := uploadSchema(entry.Input)
	properties := entry.Input["properties"].(map[string]any)
	for k, v := range mcpGuide.Properties[op.Kind] {
		properties[k] = v
	}
	for _, example := range entry.Examples {
		fields := example["input"].(map[string]any)
		for field, value := range fields {
			if op.Bind[field] == "file" {
				fields[field] = uploadExample(value)
			}
		}
		for _, raw := range entry.Input["required"].([]any) {
			key := raw.(string)
			if _, ok := fields[key]; !ok {
				fields[key] = "<" + key + ">"
			}
		}
	}
	view := op.brief(name)
	view["input"] = schema
	view["examples"] = entry.Examples
	return view
}

// A single binary part takes a transfer ID. A map of parts can also
// receive an entire uploaded folder, without guessing its field name.
func uploadSchema(value any) (any, bool) {
	binary := false
	switch node := value.(type) {
	case []any:
		for i, v := range node {
			x, part := uploadSchema(v)
			node[i] = x
			binary = binary || part
		}
	case map[string]any:
		if node["type"] == "string" && node["format"] == "binary" {
			return mcpGuide.Upload, true
		}
		folder := false
		for k, v := range node {
			x, part := uploadSchema(v)
			node[k] = x
			if k == "additionalProperties" && part {
				folder = true
			}
			binary = binary || part
		}
		if node["type"] == "object" && folder {
			shape := map[string]any{"type": "object", "additionalProperties": node["additionalProperties"]}
			delete(node, "type")
			delete(node, "additionalProperties")
			node["anyOf"] = []any{mcpGuide.Folder, shape}
		}
	}
	return value, binary
}

func uploadExample(value any) any {
	switch item := value.(type) {
	case string:
		return "<upload id>"
	case map[string]any:
		for k, v := range item {
			item[k] = uploadExample(v)
		}
	case []any:
		for i, v := range item {
			item[i] = uploadExample(v)
		}
	}
	return value
}
