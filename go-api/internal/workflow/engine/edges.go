package engine

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Reserve all explicitly supplied IDs before filling gaps. The ordinal comes
// from the complete DSL, while uniqueness is local to the owning frame.
func (h hierarchy) prepareEdges(raw []map[string]any) ([]Edge, error) {
	edges := make([]Edge, len(raw))
	reserved := map[string]map[string]bool{}
	scopes := make([]string, len(raw))
	for i, row := range raw {
		if _, ok := row["sourceHandle"]; !ok && row != nil {
			row["sourceHandle"] = "source"
		}
		for _, field := range []string{"source", "target", "sourceHandle"} {
			if _, ok := row[field].(string); !ok {
				return nil, issue("INVALID_EDGE", "", "Graph edge at index %d: %s must be a string.", i, field)
			}
		}
		source, target := row["source"].(string), row["target"].(string)
		id, _ := row["id"].(string)
		edges[i] = Edge{id, source, target, row["sourceHandle"].(string)}
		a, b := h.nodes[source], h.nodes[target]
		scope := ""
		if a != nil && b != nil && a.owner == b.owner {
			scope = a.owner
			if id != "" && reserved[scope][id] {
				return nil, issue("DUPLICATE_EDGE_ID", "", "Duplicate graph edge ID: %s in scope '%s'", id, scope)
			}
		}
		scopes[i] = scope
		if reserved[scope] == nil {
			reserved[scope] = map[string]bool{}
		}
		if id != "" {
			reserved[scope][id] = true
		}
	}
	next := map[string]int{}
	for i, e := range edges {
		if e.ID != "" {
			continue
		}
		if _, ok := raw[i]["id"]; ok {
			return nil, errors.New("Graph edge ID must be a non-empty string")
		}
		owner := scopes[i]
		for j := max(i, next[owner]); ; j++ {
			id := "edge_" + strconv.Itoa(j)
			if !reserved[owner][id] {
				edges[i].ID = id
				reserved[owner][id] = true
				next[owner] = j + 1
				break
			}
		}
	}
	if err := h.validateOwners(); err != nil {
		return nil, err
	}
	for _, e := range edges {
		a, b := h.nodes[e.Source], h.nodes[e.Target]
		if a != nil && b != nil && a.owner != b.owner {
			return nil, fmt.Errorf("Edge '%s->%s' crosses container scopes '%s' and '%s'", e.Source, e.Target, a.owner, b.owner)
		}
	}
	return edges, nil
}

func (h hierarchy) connect(edges []Edge, frames map[string]*Plan) error {
	var issues []Issue
	for i, e := range edges {
		a, b := h.nodes[e.Source], h.nodes[e.Target]
		if a == nil {
			issues = append(issues, Issue{"MISSING_NODE", e.Source, fmt.Sprintf("Edge %s references unknown source node '%s'.", e.ID, e.Source)})
		}
		if b == nil {
			issues = append(issues, Issue{"MISSING_NODE", e.Target, fmt.Sprintf("Edge %s references unknown target node '%s'.", e.ID, e.Target)})
		}
		if a == nil || b == nil {
			continue
		}
		p := frames[a.owner]
		if p.legacyEdges == nil {
			p.legacyEdges = map[string]string{}
		}
		p.legacyEdges["edge_"+strconv.Itoa(i)] = e.ID
		p.edges = append(p.edges, e)
		p.outgoing[e.Source] = append(p.outgoing[e.Source], e)
		p.incoming[e.Target] = append(p.incoming[e.Target], e)
	}
	if len(issues) > 0 {
		return &ValidationError{issues}
	}
	return h.checkCycles(frames)
}

// Walk successors in source order, including disconnected child graphs.
// An explicit stack avoids recursion proportional to the graph depth.
func (h hierarchy) checkCycles(frames map[string]*Plan) error {
	visited := map[string]bool{}
	active := map[string]int{}
	var path []string
	var positions []int
	for _, id := range h.order {
		if visited[id] {
			continue
		}
		p := frames[h.nodes[id].owner]
		path = append(path, id)
		positions = append(positions, 0)
		for len(path) > 0 {
			i := len(path) - 1
			v := path[i]
			active[v] = i
			visited[v] = true
			if positions[i] == len(p.outgoing[v]) {
				delete(active, v)
				path, positions = path[:i], positions[:i]
				continue
			}
			target := p.outgoing[v][positions[i]].Target
			positions[i]++
			if j, ok := active[target]; ok {
				return issue("CYCLE", target, "Graph scope '%s' contains a cycle: %s -> %s", h.nodes[target].owner, strings.Join(path[j:], " -> "), target)
			}
			if !visited[target] {
				path = append(path, target)
				positions = append(positions, 0)
			}
		}
	}
	return nil
}
