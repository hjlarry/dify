package generation

import "strings"

// Top-level nodes use the longest path through the DAG. Merges follow
// the deepest input and siblings retain their order within a column.
// Validation reports cycles separately, so layout must tolerate them.
func (g Graph) layout() {
	var top []Object
	degree := map[string]int{}
	for _, n := range g.Nodes {
		if id := text(n["id"]); id != "" && text(n["parentId"]) == "" {
			top = append(top, n)
			degree[id] = 0
		}
	}
	depth := g.layers(degree)
	position(top, depth)
}

// layers consumes the zero-initialized degree table, leaving a positive
// count for nodes trapped in a cycle or depending on one.
func (g Graph) layers(degree map[string]int) map[string]int {
	links := map[string][]string{}
	seen := map[[2]string]bool{}
	for _, e := range g.Edges {
		s, t := text(e["source"]), text(e["target"])
		_, a := degree[s]
		_, b := degree[t]
		k := [2]string{s, t}
		if !a || !b || s == t || seen[k] {
			continue
		}
		seen[k] = true
		links[s] = append(links[s], t)
		degree[t]++
	}
	depth := map[string]int{}
	var queue []string
	for id, incoming := range degree {
		if incoming == 0 {
			depth[id] = 0
			queue = append(queue, id)
		}
	}
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		for _, next := range links[id] {
			depth[next] = max(depth[next], depth[id]+1)
			degree[next]--
			if degree[next] == 0 {
				queue = append(queue, next)
			}
		}
	}
	return depth
}

func position(top []Object, depth map[string]int) {
	overflow := 0
	for _, d := range depth {
		overflow = max(overflow, d+1)
	}
	lanes := map[int]int{}
	for _, n := range top {
		d, ok := depth[text(n["id"])]
		if !ok {
			d = overflow
		}
		n["position"] = Object{"x": 80 + 320*d, "y": 280 + 160*lanes[d]}
		lanes[d]++
	}
}

func fillNode(node Object) {
	data := ensureObject(node, "data")
	kind := text(data["type"])
	if kind == "iteration-start" || kind == "loop-start" {
		node["type"] = "custom-" + kind
	} else {
		setDefault(node, "type", "custom")
	}
	setDefault(data, "title", text(node["id"]))
	setDefault(data, "desc", "")
	setDefault(data, "selected", false)
	if text(node["parentId"]) != "" {
		setDefault(node, "zIndex", 1002)
		setDefault(node, "extent", "parent")
	}
	setDefault(node, "position", Object{"x": 0, "y": 0})
	setDefault(node, "positionAbsolute", cloneObject(obj(node["position"])))
	setDefault(node, "width", 244)
	setDefault(node, "height", 100)
	setDefault(node, "sourcePosition", "right")
	setDefault(node, "targetPosition", "left")
}

func fillEdge(edge Object) {
	setDefault(edge, "type", "custom")
	setDefault(edge, "sourceHandle", "source")
	setDefault(edge, "targetHandle", "target")
}

func (g *Graph) canvas() {
	g.layout()
	parents, kinds := map[string]string{}, map[string]string{}
	for _, n := range g.Nodes {
		fillNode(n)
		id := text(n["id"])
		parents[id] = text(n["parentId"])
		kinds[id] = text(obj(n["data"])["type"])
	}
	repairHandles(g.Nodes, g.Edges)
	seen := map[[4]string]bool{}
	edges := make([]Object, 0, len(g.Edges))
	for _, e := range g.Edges {
		fillEdge(e)
		s, t := text(e["source"]), text(e["target"])
		key := [4]string{s, text(e["sourceHandle"]), t, text(e["targetHandle"])}
		if seen[key] {
			continue
		}
		seen[key] = true
		e["id"] = strings.Join(key[:], "-")
		data := ensureObject(e, "data")
		setDefault(data, "sourceType", kinds[s])
		setDefault(data, "targetType", kinds[t])
		container := ""
		if p := parents[s]; p != "" && p == parents[t] {
			container = kinds[p]
		}
		setDefault(data, "isInIteration", container == "iteration")
		setDefault(data, "isInLoop", container == "loop")
		if container == "iteration" || container == "loop" {
			setDefault(data, container+"_id", parents[s])
			setDefault(e, "zIndex", 1002)
		}
		edges = append(edges, e)
	}
	g.Edges = edges
	viewport := emptyGraph().Viewport
	for k := range viewport {
		if v, ok := number(g.Viewport[k]); ok {
			viewport[k] = v
		}
	}
	g.Viewport = viewport
}
