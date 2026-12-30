package fragment

import (
	"cmp"
	"maps"
	"slices"
)

func describeNode(n *Node, limit int) Object {
	names := outputs(*n).names
	routes := handles(*n)
	return Object{"id": n.ID, "type": n.Kind(), "title": text(n.Data["title"]), "parent": n.Parent,
		"outputs": names[:min(limit, len(names))], "handles": routes[:min(limit, len(routes))]}
}

func (g *draftGraph) Inspect(id string, includeConfig bool) Object {
	n, err := g.node(id)
	if err != nil {
		return Object{"error": "Node unavailable in draft"}
	}
	node := describeNode(n, 64)
	refs := n.references()
	node["references"] = refs[:min(referenceLimit, len(refs))]
	result := adjacent(g.links, n.ID)
	result["node"] = node
	if includeConfig {
		result["config"] = sanitizedConfig(n.Data)
	}
	return result
}

func (g *draftGraph) Search(query, kind string, offset int) Object {
	match := matchesNode(query, kind)
	var matches []Object
	for _, id := range g.order {
		n := g.nodes[id]
		if match(id, text(n.Data["title"])+" "+text(n.Data["desc"]), n.Kind()) {
			matches = append(matches, describeNode(n, summaryOutputLimit))
		}
	}
	return Paginate("nodes", matches, offset, nodePageSize)
}

func (g *draftGraph) Find(key, output string) Object {
	id := g.resolve(key)
	var matches []Object
	for _, k := range g.order {
		matches = appendReferences(matches, k, g.nodes[k].references(), id, output)
		if len(matches) > referenceLimit {
			break
		}
	}
	return Bounded("matches", matches, referenceLimit)
}

func (g *draftGraph) Variables(id, parent string) Object {
	above := map[string]bool{}
	scope := ""
	switch {
	case id != "":
		target, err := g.node(id)
		if err != nil {
			return Object{"error": "Node unavailable in draft"}
		}
		scope = target.Parent
		above = g.incoming().scope(target)
	case parent != "":
		c, err := g.node(parent)
		if err != nil || !container(c.Kind()) {
			return Object{"error": "Container unavailable in draft"}
		}
		scope = c.ID
		above = g.incoming().ancestors(scope)
		above[scope] = true
		for key, n := range g.nodes {
			if n.Parent == scope && !entry(n.Kind()) {
				above[key] = true
			}
		}
	default:
		for key, n := range g.nodes {
			if n.Parent == "" {
				above[key] = true
			}
		}
	}
	var vars []Object
	add := func(key, name, typ, source string) {
		vars = append(vars, Object{"selector": []string{key, name}, "type": typ, "source_type": source})
	}
	if g.chat {
		add("sys", "query", "string", "sys")
		for _, v := range g.conversation {
			add("conversation", v.Name, v.Type, "conversation")
		}
	}
	for _, v := range g.environment {
		add("env", v.Name, v.Type, "env")
	}
	if c := g.nodes[scope]; scope != "" && c != nil {
		switch c.Kind() {
		case "iteration":
			add(c.ID, "item", "any", c.Kind())
			add(c.ID, "index", "number", c.Kind())
		case "loop":
			p := outputs(*c)
			for _, name := range p.names {
				add(c.ID, name, cmp.Or(p.types[name], "unknown"), c.Kind())
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(above)) {
		n := g.nodes[key]
		if n == nil || key == scope || entry(n.Kind()) {
			continue
		}
		emit := func(path []string, typ string) {
			vars = append(vars, Object{"selector": path, "type": typ, "source_type": n.Kind(), "source_title": text(n.Data["title"])})
		}
		p := outputs(*n)
		for _, name := range p.names {
			emit([]string{n.ID, name}, cmp.Or(p.types[name], "unknown"))
			if name == "structured_output" && n.Kind() == "llm" {
				props := schemaProperties(structuredSchema(n.Data))
				for _, field := range n.order.fields["structured_output"].fields["schema"].fields["properties"].keys(props) {
					emit([]string{n.ID, name, field}, cmp.Or(text(obj(props[field])["type"]), "unknown"))
					if len(vars) > variableLimit {
						break
					}
				}
			}
			if len(vars) > variableLimit {
				return Bounded("variables", vars, variableLimit)
			}
		}
	}
	return Bounded("variables", vars, variableLimit)
}
