package fragment

import (
	"fmt"
	"maps"
	"slices"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

type draftGraph struct {
	nodes                     map[string]*Node
	order                     []string
	links                     []Link
	aliases                   map[string]string
	environment, conversation []Variable
	chat                      bool
}

func uniqueVariables(vars []Variable) []Variable {
	result := []Variable{}
	seen := map[string]int{}
	for _, v := range vars {
		if index, ok := seen[v.Name]; ok {
			result[index] = v
			continue
		}
		seen[v.Name] = len(result)
		result = append(result, v)
	}
	return result
}

func newGraph(d Draft, chat bool) (draftGraph, error) {
	g := draftGraph{nodes: map[string]*Node{}, aliases: map[string]string{}, links: slices.Clone(d.Links), chat: chat, environment: uniqueVariables(d.Environment), conversation: uniqueVariables(d.Conversation)}
	for _, n := range d.Nodes {
		if g.nodes[n.ID] != nil {
			return draftGraph{}, errtext.New("Duplicate canvas IDs.")
		}
		n.Data = obj(cloneValue(n.Data))
		if n.Data == nil {
			return draftGraph{}, errtext.New("Malformed initial canvas data.")
		}
		g.nodes[n.ID] = &n
		g.order = append(g.order, n.ID)
		if entry(n.Kind()) && n.Parent != "" {
			g.aliases[n.Parent+".start"] = n.ID
		}
	}
	return g, nil
}

func (g *draftGraph) resolve(key string) string {
	if id, ok := g.aliases[key]; ok {
		return id
	}
	return key
}

func (g *draftGraph) node(key string) (*Node, error) {
	if n := g.nodes[g.resolve(key)]; n != nil {
		return n, nil
	}
	return nil, errtext.Errorf("Unknown node: %.128s. Define it first.", key)
}

func (g *draftGraph) ExistingType(key string) string {
	if n := g.nodes[g.resolve(key)]; n != nil {
		if n.Kind() == "agent" && fmt.Sprint(n.Data["version"]) == "2" {
			return "agent-v2"
		}
		return n.Kind()
	}
	return ""
}

type incoming map[string][]string

func (g *draftGraph) incoming() incoming {
	in := incoming{}
	for _, edge := range g.links {
		if g.nodes[edge.Source] != nil && g.nodes[edge.Target] != nil {
			in[edge.Target] = append(in[edge.Target], edge.Source)
		}
	}
	return in
}

func (in incoming) ancestors(id string) map[string]bool {
	seen := map[string]bool{}
	pending := slices.Clone(in[id])
	for len(pending) > 0 {
		last := len(pending) - 1
		key := pending[last]
		pending = pending[:last]
		if !seen[key] {
			seen[key] = true
			pending = append(pending, in[key]...)
		}
	}
	return seen
}

func (in incoming) scope(n *Node) map[string]bool {
	above := in.ancestors(n.ID)
	if n.Parent != "" {
		maps.Copy(above, in.ancestors(n.Parent))
		above[n.Parent] = true
	}
	return above
}

// A loop can read earlier initializers during setup and its own children
// in exit tests. Assignment destinations are writes, even if the source
// of the same assignment also reads that variable.
type read struct {
	path  []string
	local bool
}

func (g *draftGraph) reads(n *Node) []read {
	var result []read
	d := n.Data
	switch n.Kind() {
	case "loop":
		initialized := map[string]bool{}
		for _, v := range list(d["loop_variables"]) {
			for _, p := range paths(v) {
				result = append(result, read{p, p[0] == n.ID && initialized[p[1]]})
			}
			initialized[text(obj(v)["label"])] = true
		}
		for _, p := range paths(d["break_conditions"]) {
			source := g.nodes[p[0]]
			result = append(result, read{p, p[0] == n.ID || source != nil && source.Parent == n.ID})
		}
		d = maps.Clone(d)
		delete(d, "loop_variables")
		delete(d, "break_conditions")
	case "assigner":
		for _, v := range list(d["items"]) {
			item := maps.Clone(obj(v))
			delete(item, "variable_selector")
			for _, p := range paths(item) {
				result = append(result, read{p, false})
			}
		}
		d = maps.Clone(d)
		delete(d, "items")
	}
	for _, p := range n.order.paths(d) {
		result = append(result, read{p, false})
	}
	return result
}
