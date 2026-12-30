package generation

import (
	"maps"
	"slices"
	"strings"
	"unicode"
)

type reference [2]string

// List literals below schema, UI and file metadata cannot be selectors.
// Text placeholders there still need to be collected.
func selectorAllowed(key string) bool {
	switch key {
	case "default", "options", "allowed_file_types", "allowed_file_extensions", "allowed_file_upload_methods", "structured_output", "required", "enum", "type":
		return false
	}
	return true
}

func sysToken(s string) bool {
	switch strings.ReplaceAll(s, " ", "") {
	case "sys.query", "sys,query":
		return true
	}
	return false
}

func selectorRef(value []any) (reference, bool) {
	if len(value) != 2 && len(value) != 3 {
		return reference{}, false
	}
	id := strings.TrimSpace(text(value[0]))
	name := strings.TrimSpace(text(value[len(value)-1]))
	if id == "" || name == "" {
		return reference{}, false
	}
	if len(value) == 3 {
		if strings.TrimSpace(text(value[1])) != "structured_output" {
			return reference{}, false
		}
		name = "structured_output." + name
	}
	return reference{id, name}, true
}

// Collection and correction share exactly the same traversal. Collecting a
// three-part structured selector must not turn arbitrary lists into bindings.
type referencePass struct {
	query string
	refs  map[reference]bool
	fixes map[reference]string
	llms  map[string]bool
}

func (p referencePass) resolve(r reference) string {
	if p.refs != nil {
		p.refs[r] = true
	}
	return p.fixes[r]
}

func (p referencePass) visit(value any, key string, allowed bool) any {
	switch v := value.(type) {
	case string:
		if p.query != "" {
			if allowed && (key == "selector" || strings.HasSuffix(key, "_selector")) && sysToken(v) {
				return p.visit([]any{p.query, "query"}, "", true)
			}
			target := "{{#" + p.query + ".query#}}"
			v = strings.ReplaceAll(strings.ReplaceAll(v, "{{#sys.query#}}", target), "{{#sys,query#}}", target)
		}
		if !strings.Contains(v, "{{#") {
			return v
		}
		return variableRef.ReplaceAllStringFunc(v, func(match string) string {
			parts := variableRef.FindStringSubmatch(match)
			if fixed := p.resolve(reference{parts[1], parts[2]}); fixed != "" {
				return "{{#" + parts[1] + "." + fixed + "#}}"
			}
			return match
		})
	case Object:
		for k, item := range v {
			next := p.visit(item, k, allowed && selectorAllowed(k))
			if p.query != "" || p.fixes != nil {
				v[k] = next
			}
		}
	case []Object:
		for _, item := range v {
			p.visit(item, "", allowed)
		}
	case []any:
		if allowed {
			if p.query != "" && (len(v) == 1 && sysToken(text(v[0])) || len(v) == 2 && v[0] == "sys" && v[1] == "query") {
				v = []any{p.query, "query"}
			}
			if ref, ok := selectorRef(v); ok {
				if fixed := p.resolve(ref); fixed != "" && (len(v) == 2 || p.llms[ref[0]]) {
					return []any{ref[0], fixed}
				}
			}
		}
		for i, item := range v {
			next := p.visit(item, "", allowed)
			if p.query != "" || p.fixes != nil {
				v[i] = next
			}
		}
		return v
	}
	return value
}

func references(nodes []Object, query string) []reference {
	pass := referencePass{query: query, refs: map[reference]bool{}}
	for _, n := range nodes {
		pass.visit(n["data"], "", true)
	}
	return slices.SortedFunc(maps.Keys(pass.refs), func(a, b reference) int { return slices.Compare(a[:], b[:]) })
}

func startLabel(s string) string {
	var out strings.Builder
	first := true
	for _, ch := range s {
		if ch == '_' {
			first = true
			continue
		}
		if first || ch >= 'A' && ch <= 'Z' {
			if out.Len() > 0 {
				out.WriteByte(' ')
			}
			ch = unicode.ToUpper(ch)
		} else {
			ch = unicode.ToLower(ch)
		}
		out.WriteRune(ch)
		first = false
	}
	return out.String()
}

func injectVariable(data Object, name string) {
	v := Object{"variable": name, "label": startLabel(name), "type": "paragraph", "required": true, "max_length": 4096, "options": []any{}}
	switch current := data["variables"].(type) {
	case []Object:
		data["variables"] = append(current, v)
	case []any:
		data["variables"] = append(current, v)
	case nil:
		data["variables"] = []any{v}
	}
}

// Normalize system query spellings first, then add missing Start fields
// before resolving dotted references. Apply all forced aliases in one pass.
func (g Graph) reconcile(mode string) {
	byID := map[string]Object{}
	counts := nameCounts(g.Nodes, "id")
	startID := ""
	for _, n := range g.Nodes {
		id := text(n["id"])
		data := obj(n["data"])
		if data["type"] == "start" && startID == "" {
			startID = id
		}
		byID[id] = data
	}
	query := startID
	if mode == "advanced-chat" {
		query = "sys"
	}
	refs := references(g.Nodes, query)
	skip := func(id string) bool { return mode == "advanced-chat" && id == "sys" }
	if start := byID[startID]; startID != "" && start["type"] == "start" && !skip(startID) {
		for _, r := range refs {
			if r[0] == startID && !strings.Contains(r[1], ".") && !declares(start, r[1]) {
				injectVariable(start, r[1])
			}
		}
	}
	pass := referencePass{fixes: map[reference]string{}, llms: map[string]bool{}}
	for _, r := range refs {
		id, name := r[0], r[1]
		data := byID[id]
		if skip(id) || data == nil || declares(data, name) {
			continue
		}
		if id == startID {
			if root, tail, _ := strings.Cut(name, "."); tail != "" && declares(data, root) {
				pass.fixes[r] = root
			}
		} else if fixed := replacement(data, name, counts[id] == 1); fixed != "" {
			pass.fixes[r] = fixed
			pass.llms[id] = data["type"] == "llm"
		}
	}
	if len(pass.fixes) > 0 {
		for _, n := range g.Nodes {
			pass.visit(n["data"], "", true)
		}
	}
}
