package generation

import (
	"cmp"
	"strings"
	"unicode"
	"unicode/utf8"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type Tool = provider.AuthoringTool
type toolKey struct{ provider, name, kind string }

func key(t Tool) toolKey { return toolKey{t.Provider, t.Name, t.Kind} }
func selectorKey(o Object) toolKey {
	return toolKey{strings.TrimSpace(cmp.Or(text(o["provider_id"]), text(o["provider_name"]))), strings.TrimSpace(text(o["tool_name"])), strings.TrimSpace(text(o["provider_type"]))}
}

func (k toolKey) lookup(tools []Tool) (*Tool, bool) {
	var found *Tool
	for i, t := range tools {
		if t.Name != k.name || t.Provider != k.provider || k.kind != "" && k.kind != t.Kind {
			continue
		}
		if found != nil && found.Kind != t.Kind {
			return nil, true
		}
		found = &tools[i]
	}
	return found, false
}

func word(c rune) bool { return c == '_' || unicode.IsLetter(c) || unicode.IsNumber(c) }

// An identifier must occupy a complete token. In particular, a bare ID
// cannot match inside mcp:scope/name or the suffix of a longer plugin ID.
func mentions(raw, id string) bool {
	for start := 0; start < len(raw); {
		i := strings.Index(raw[start:], id)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(id)
		left, _ := utf8.DecodeLastRuneInString(raw[:i])
		right, size := utf8.DecodeRuneInString(raw[end:])
		start = i + 1
		if word(left) || strings.ContainsRune("/.:@-", left) || word(right) || strings.ContainsRune("/@-", right) {
			continue
		}
		if right == '.' || right == ':' {
			next, _ := utf8.DecodeRuneInString(raw[end+size:])
			if word(next) {
				continue
			}
		}
		return true
	}
	return false
}

func matchesID(t Tool, raw string, fold bool) bool {
	id := t.Provider + "/" + t.Name
	if fold {
		id = strings.ToLower(id)
	}
	return mentions(raw, id) || t.Kind == "mcp" && mentions(raw, "mcp:"+id)
}

// An explicit provider type, even a malformed one, is authoritative.
// A legacy provider/name pair may only resolve to one native identity.
func PlannedTool(node Object, tools []Tool) (*Tool, bool) {
	if sel := obj(node["tool"]); sel != nil {
		k := selectorKey(sel)
		_, typed := sel["provider_type"]
		if typed && k.kind == "" {
			return nil, true
		}
		match, ambiguous := k.lookup(tools)
		if match != nil || ambiguous || typed {
			return match, match == nil
		}
	}
	var found *Tool
	for i, t := range tools {
		if matchesID(t, text(node["purpose"]), false) {
			if found != nil && key(*found) != key(t) {
				return nil, false
			}
			found = &tools[i]
		}
	}
	return found, false
}

func (p Plan) ToolIssues(tools []Tool) []Issue {
	var issues []Issue
	for _, node := range p.Nodes {
		if node["node_type"] != "tool" {
			continue
		}
		if _, invalid := PlannedTool(node, tools); invalid {
			id := text(node["id"])
			issues = append(issues, Issue{"UNKNOWN_TOOL", "Planned Tool identity is unavailable or ambiguous; select an exact installed provider type.", &id})
		}
	}
	return issues
}

func (r Request) pinned(tools []Tool) map[toolKey]bool {
	pinned := map[toolKey]bool{}
	raw := strings.ToLower(r.Instruction + "\n" + r.IdealOutput)
	for _, t := range tools {
		if matchesID(t, raw, true) {
			pinned[key(t)] = true
		}
	}
	if r.Current != nil {
		for _, node := range r.Current.Nodes {
			data := obj(node["data"])
			if data["type"] == "tool" {
				k := selectorKey(data)
				k.kind = cmp.Or(k.kind, "builtin")
				pinned[k] = true
			}
		}
	}
	return pinned
}
