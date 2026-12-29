package domain

// MCPInputTypes preserves the declared order for the editor. At invocation a
// multi-type union must keep the caller's JSON type instead of coercing it.
func MCPInputTypes(property Object) []string {
	var kinds []string
	seen := map[string]bool{}
	add := func(value any) {
		kind, _ := value.(string)
		switch kind {
		case "", "null":
			return
		case "integer", "float":
			kind = "number"
		}
		if !seen[kind] {
			seen[kind] = true
			kinds = append(kinds, kind)
		}
	}
	var collect func(Object, int)
	collect = func(p Object, depth int) {
		if depth >= 16 {
			return
		}
		if ts, ok := p["type"].([]any); ok {
			for _, t := range ts {
				add(t)
			}
		} else {
			add(p["type"])
		}
		for _, key := range []string{"anyOf", "oneOf", "allOf"} {
			branches, _ := p[key].([]any)
			for _, x := range branches {
				if obj, ok := x.(Object); ok {
					collect(obj, depth+1)
				}
			}
		}
	}
	collect(property, 0)
	return kinds
}
