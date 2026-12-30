package generation

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var invalidID = regexp.MustCompile(`[^a-zA-Z0-9_]`)
var lenientRef = regexp.MustCompile(`\{\{#([^#.{}]+)\.([^#]+)#\}\}`)

func uniqueID(base string, used map[string]bool) string {
	name := base
	for i := 2; used[name]; i++ {
		name = fmt.Sprintf("%s_%d", base, i)
	}
	used[name] = true
	return name
}

// Reserve every already-valid ID before rewriting model-generated names.
// Container entry IDs can contain parent IDs, so replace longer keys first.
func (g Graph) sanitizeIDs() {
	used := map[string]bool{}
	for _, n := range g.Nodes {
		if id := text(n["id"]); !invalidID.MatchString(id) {
			used[id] = true
		}
	}
	renames := map[string]string{}
	var keys []string
	seq := 0
	for _, n := range g.Nodes {
		id := text(n["id"])
		if !invalidID.MatchString(id) {
			continue
		}
		base := invalidID.ReplaceAllString(id, "")
		if base == "" {
			seq++
			base = fmt.Sprintf("node_%d", seq)
		}
		keys = append(keys, id)
		renames[id] = uniqueID(base, used)
		n["id"] = renames[id]
	}
	if len(keys) == 0 {
		return
	}
	slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(utf8.RuneCountInString(b), utf8.RuneCountInString(a)) })
	rewriteID := func(s string) string {
		for _, key := range keys {
			s = strings.ReplaceAll(s, key, renames[key])
		}
		return s
	}
	for _, e := range g.Edges {
		for _, k := range []string{"source", "target"} {
			if id := renames[text(e[k])]; id != "" {
				e[k] = id
			}
		}
		if id, ok := e["id"].(string); ok {
			e["id"] = rewriteID(id)
		}
	}
	var visit func(any)
	visit = func(v any) {
		switch x := v.(type) {
		case Object:
			for k, raw := range x {
				switch field := raw.(type) {
				case string:
					switch k {
					case "start_node_id", "iteration_id", "loop_id", "parentId":
						field = rewriteID(field)
					}
					x[k] = lenientRef.ReplaceAllStringFunc(field, func(match string) string {
						parts := lenientRef.FindStringSubmatch(match)
						return "{{#" + cmp.Or(renames[parts[1]], parts[1]) + "." + parts[2] + "#}}"
					})
				case []any:
					if len(field) == 2 {
						if _, ok := field[1].(string); ok && renames[text(field[0])] != "" {
							field[0] = renames[text(field[0])]
							continue
						}
					}
					visit(field)
				default:
					visit(raw)
				}
			}
		case []any:
			for _, item := range x {
				visit(item)
			}
		case []Object:
			for _, item := range x {
				visit(item)
			}
		}
	}
	for _, n := range g.Nodes {
		if id := renames[text(n["parentId"])]; id != "" {
			n["parentId"] = id
		}
		visit(n["data"])
	}
}
