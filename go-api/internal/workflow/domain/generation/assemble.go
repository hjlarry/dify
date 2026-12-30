package generation

import "cmp"

// Graph values decoded from model replies and drafts are mutable. Assembly,
// reference repair and layout must not edit the caller's active draft.
func cloneValue(v any) any {
	switch x := v.(type) {
	case Object:
		return cloneObject(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = cloneValue(item)
		}
		return out
	case []Object:
		out := make([]Object, len(x))
		for i, item := range x {
			out[i] = cloneObject(item)
		}
		return out
	}
	return v
}

func cloneObject(m Object) Object {
	result := make(Object, len(m))
	for k, v := range m {
		result[k] = cloneValue(v)
	}
	return result
}

func setDefault(v Object, key string, value any) {
	if _, exists := v[key]; !exists {
		v[key] = value
	}
}

func ensureObject(m Object, key string) Object {
	if data := obj(m[key]); data != nil {
		return data
	}
	data := Object{}
	m[key] = data
	return data
}

func configNode(n, existing, config Object, keep bool) Object {
	node := cloneObject(existing)
	if keep {
		return node
	}
	id, kind := text(n["id"]), text(n["node_type"])
	data := cloneObject(config)
	delete(data, "selected")
	if kind == "llm" && existing == nil {
		setDefault(data, "reasoning_format", "separated")
	}
	data["type"], data["title"], data["desc"] = kind, cmp.Or(text(n["label"]), id), text(n["purpose"])
	node["id"], node["data"] = id, data
	if kind == "custom-note" {
		node["type"], data["type"] = "custom-note", ""
	}
	return node
}

func containerMarker(node Object, kind string) Object {
	id := text(node["id"])
	start := id + "start"
	ensureObject(node, "data")["start_node_id"] = start
	setDefault(node, "width", 808)
	setDefault(node, "height", 204)
	setDefault(node, "zIndex", 1)
	marker := "isInLoop"
	if kind == "iteration" {
		marker = "isInIteration"
	}
	return Object{
		"id": start, "type": "custom-" + kind + "-start", "parentId": id,
		"extent": "parent", "draggable": false, "selectable": false, "zIndex": 1002,
		"position": Object{"x": 60, "y": 78},
		"data":     Object{"type": kind + "-start", "title": "", "desc": "", "selected": false, marker: true},
	}
}

// Assemble expands semantic replies in plan order, independent of completion
// order. Only the server can synthesize a loop or iteration entry marker.
func (b Builder) Assemble(configs map[string]Object) Graph {
	graph := emptyGraph()
	labels, types := map[string]string{}, map[string]string{}
	for _, n := range b.Plan.Nodes {
		id := text(n["id"])
		if label := text(n["label"]); label != "" {
			labels[label] = id
		}
		types[id] = text(n["node_type"])
	}
	children := map[string][]string{}
	var containers []string
	for _, n := range b.Plan.Nodes {
		id := text(n["id"])
		node := configNode(n, b.Existing[id], configs[id], b.Keep(n))
		parent := text(n["parent"])
		parent = cmp.Or(labels[parent], parent)
		oldParent := text(node["parentId"])
		if parent == "" && types[oldParent] != "" {
			parent = oldParent
		}
		if parent != "" {
			if len(children[parent]) == 0 {
				containers = append(containers, parent)
			}
			node["parentId"] = parent
			setDefault(node, "position", Object{"x": 240 + 260*len(children[parent]), "y": 60})
			data := ensureObject(node, "data")
			switch types[parent] {
			case "iteration":
				setDefault(data, "isInIteration", true)
				setDefault(data, "iteration_id", parent)
			case "loop":
				setDefault(data, "isInLoop", true)
				setDefault(data, "loop_id", parent)
			}
			children[parent] = append(children[parent], id)
		} else if oldParent != "" {
			for _, key := range []string{"parentId", "extent", "zIndex", "position", "positionAbsolute"} {
				delete(node, key)
			}
			for _, key := range []string{"isInIteration", "iteration_id", "isInLoop", "loop_id"} {
				delete(obj(node["data"]), key)
			}
		}
		graph.Nodes = append(graph.Nodes, node)
		if kind := types[id]; kind == "iteration" || kind == "loop" {
			graph.Nodes = append(graph.Nodes, containerMarker(node, kind))
		}
	}

	wired := map[string]bool{}
	for _, e := range b.Plan.Edges {
		source, target := text(e["source"]), text(e["target"])
		edge := Object{"source": source, "target": target}
		if h := cmp.Or(text(e["source_handle"]), text(e["sourceHandle"])); h != "" {
			edge["sourceHandle"] = h
		}
		if h := cmp.Or(text(e["target_handle"]), text(e["targetHandle"])); h != "" {
			edge["targetHandle"] = h
		}
		graph.Edges = append(graph.Edges, edge)
		wired[source] = true
	}
	previous := map[string]string{}
	if g := b.Request.Current; g != nil {
		for _, e := range g.Edges {
			previous[text(e["source"])] = text(e["target"])
		}
	}
	for _, parent := range containers {
		start := parent + "start"
		if wired[start] {
			continue
		}
		// A reordered plan does not change the existing entry point when
		// the same child still belongs to the container.
		target := children[parent][0]
		for _, id := range children[parent] {
			if id == previous[start] {
				target = id
				break
			}
		}
		graph.Edges = append(graph.Edges, Object{"source": start, "target": target})
	}
	return graph
}
