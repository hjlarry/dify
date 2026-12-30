package generation

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type branches struct {
	handles      []string
	aliases      map[string]string
	plainFailure bool
}

func canonicalHandle(value string, underscore bool) string {
	return strings.Map(func(ch rune) rune {
		if unicode.IsLetter(ch) || unicode.IsNumber(ch) || underscore && ch == '_' {
			return unicode.ToLower(ch)
		}
		return -1
	}, value)
}

func (b branches) addAlias(name, target string) {
	id := canonicalHandle(name, false)
	if existing, ok := b.aliases[id]; ok && existing != target {
		// The same label may be assigned to several classifier classes.
		b.aliases[id] = ""
	} else {
		b.aliases[id] = target
	}
}

func declaredBranches(data Object) branches {
	b := branches{aliases: map[string]string{}}
	add := func(target, aliases string) {
		for _, name := range strings.Fields(aliases) {
			b.addAlias(name, target)
		}
	}
	named := true
	switch data["type"] {
	case "if-else":
		if data["cases"] == nil {
			b.handles = append(b.handles, "true")
		} else {
			for _, c := range objects(data["cases"]) {
				if id := text(c["case_id"]); id != "" {
					b.handles = append(b.handles, id)
				}
			}
		}
		if len(b.handles) == 1 {
			add(b.handles[0], "if then yes truebranch ifbranch case case1")
		}
		b.handles = append(b.handles, "false")
		add("false", "else otherwise default no not elsebranch falsebranch")
	case "question-classifier":
		for _, c := range objects(data["classes"]) {
			if id := text(c["id"]); id != "" {
				b.handles = append(b.handles, id)
				if name := text(c["name"]); name != "" {
					b.addAlias(name, id)
				}
			}
		}
	case "human-input":
		for _, a := range objects(data["user_actions"]) {
			if id := text(a["id"]); id != "" {
				b.handles = append(b.handles, id)
				for _, key := range []string{"title", "label", "name"} {
					if name := text(a[key]); name != "" {
						b.addAlias(name, id)
					}
				}
			}
		}
		b.handles = append(b.handles, "__timeout")
		add("__timeout", "timeout timedout ontimeout expired expire expiry")
	default:
		named = false
	}
	if data["error_strategy"] == "fail-branch" {
		if !named {
			b.plainFailure = true
			b.handles = append(b.handles, "source")
			add("source", "success ok next onsuccess")
		}
		b.handles = append(b.handles, "fail-branch")
		add("fail-branch", "fail failure failed error onerror onfailure exception failbranch errorbranch onfail fallback")
	}
	return b
}

func (b branches) match(s string) string {
	normalized := canonicalHandle(s, true)
	alias := b.aliases[canonicalHandle(s, false)]
	var stem string
	count := 0
	for _, h := range b.handles {
		key := canonicalHandle(h, true)
		if key == normalized {
			return h
		}
		if utf8.RuneCountInString(normalized) >= 3 && utf8.RuneCountInString(key) >= 3 && (strings.HasPrefix(key, normalized) || strings.HasPrefix(normalized, key)) {
			count++
			stem = h
		}
	}
	if count != 1 {
		return alias
	}
	if alias != "" && alias != stem {
		return ""
	}
	return stem
}

func repairHandles(nodes, edges []Object) {
	byID := map[string][]Object{}
	for _, e := range edges {
		id := text(e["source"])
		byID[id] = append(byID[id], e)
	}
	for _, n := range nodes {
		if outgoing := byID[text(n["id"])]; len(outgoing) > 0 {
			b := declaredBranches(obj(n["data"]))
			if len(b.handles) > 0 {
				b.repair(outgoing)
			}
		}
	}
}

func sourceHandle(e Object) string {
	if e["sourceHandle"] == nil {
		return "source"
	}
	return text(e["sourceHandle"])
}

// Only force a rewiring when assignment is unambiguous. Never spend the
// timeout or failure outlet to conceal a missing ordinary branch.
func (b branches) repair(edges []Object) {
	taken, names := map[string]bool{}, map[string]bool{}
	var unnamed, named []Object
	for _, e := range edges {
		handle := sourceHandle(e)
		switch {
		case slices.Contains(b.handles, handle):
			taken[handle] = true
		case handle == "" || handle == "source":
			unnamed = append(unnamed, e)
		default:
			if match := b.match(handle); match != "" {
				e["sourceHandle"] = match
				taken[match] = true
			} else {
				named = append(named, e)
				names[handle] = true
			}
		}
	}
	var unused []string
	for _, h := range b.handles {
		if !taken[h] && h != "__timeout" && h != "fail-branch" {
			unused = append(unused, h)
		}
	}
	if len(named) == 0 && len(unnamed) <= len(unused) {
		for i, e := range unnamed {
			e["sourceHandle"] = unused[i]
		}
	} else if len(unnamed) == 0 && len(names) == 1 && len(unused) == 1 && !b.plainFailure && (!slices.Contains(b.handles, "fail-branch") || taken["fail-branch"]) {
		for _, e := range named {
			e["sourceHandle"] = unused[0]
		}
	}
}
