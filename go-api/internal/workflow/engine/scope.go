package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

type nodeConfig struct {
	id     string
	data   map[string]any
	owners []string
	owner  string
}

func candidates(id string, raw, data map[string]any) ([]string, error) {
	if v, ok := data["container_id"]; ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("Node '%s' data.container_id must be a string", id)
		}
		if s == "" {
			return nil, nil
		}
		return []string{s}, nil
	}
	if v := raw["parentId"]; v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("Node '%s' parentId must be a string", id)
		}
		if s != "" {
			return []string{s}, nil
		}
	}
	var owners []string
	for _, field := range []string{"iteration_id", "loop_id"} {
		if data[field] == nil {
			continue
		}
		s, ok := data[field].(string)
		if !ok {
			return nil, fmt.Errorf("Node '%s' data.%s must be a string", id, field)
		}
		if s != "" && !slices.Contains(owners, s) {
			owners = append(owners, s)
		}
	}
	return owners, nil
}

type hierarchy struct {
	nodes    map[string]*nodeConfig
	order    []string
	children map[string][]string
}

// Nested legacy graphs can store both the enclosing iteration and loop.
// Only a strict descendant of the other candidate is a valid direct owner.
func (h hierarchy) descendedFrom(id, ancestor string) bool {
	pending := []string{id}
	seen := map[string]bool{}
	for len(pending) > 0 {
		i := len(pending) - 1
		current := pending[i]
		pending = pending[:i]
		if current == ancestor {
			return true
		}
		if n := h.nodes[current]; n != nil && !seen[current] {
			pending = append(pending, n.owners...)
			seen[current] = true
		}
	}
	return false
}

func normalize(nodes []map[string]any) (*hierarchy, error) {
	h := &hierarchy{nodes: map[string]*nodeConfig{}, children: map[string][]string{}}
	for _, raw := range nodes {
		if raw["type"] == "custom-note" {
			continue
		}
		id, _ := raw["id"].(string)
		if id == "" {
			value := fmt.Sprint(raw["id"])
			if raw["id"] == nil {
				value = "None"
			} else if raw["id"] == "" {
				value = "''"
			}
			return nil, issue("INVALID_NODE_ID", "", "Graph node ID must be a non-empty string: %s", value)
		}
		if h.nodes[id] != nil {
			return nil, issue("DUPLICATE_NODE_ID", id, "Duplicate graph node ID: %s", id)
		}
		data, _ := raw["data"].(map[string]any)
		owners, err := candidates(id, raw, data)
		if err != nil {
			return nil, err
		}
		h.nodes[id] = &nodeConfig{id: id, data: data, owners: owners}
		h.order = append(h.order, id)
	}
	for _, id := range h.order {
		n := h.nodes[id]
		switch len(n.owners) {
		case 1:
			n.owner = n.owners[0]
		case 2:
			a, b := n.owners[0], n.owners[1]
			first, second := h.descendedFrom(a, b), h.descendedFrom(b, a)
			if first == second {
				return nil, fmt.Errorf("Node '%s' has ambiguous legacy container owners; set data.container_id", id)
			}
			if first {
				n.owner = a
			} else {
				n.owner = b
			}
		}
		if n.data != nil {
			n.data["container_id"] = n.owner
		}
		h.children[n.owner] = append(h.children[n.owner], id)
	}
	return h, nil
}

func (h hierarchy) validateOwners() error {
	queue := slices.Clone(h.children[""])
	for i := 0; i < len(queue); i++ {
		queue = append(queue, h.children[queue[i]]...)
	}
	if len(queue) == len(h.order) {
		return nil
	}
	seen := map[string]bool{}
	for _, id := range queue {
		seen[id] = true
	}
	var missing []string
	for _, id := range h.order {
		if !seen[id] {
			missing = append(missing, "'"+id+"'")
		}
	}
	slices.Sort(missing)
	return errors.New("Nodes reference unknown or cyclic containers: [" + strings.Join(missing, ", ") + "]")
}

// isolate promotes one node to the top frame. Keep edges that touch its
// descendants, including invalid cross-scope edges for normal validation.
func (h *hierarchy) isolate(entry string, edges []map[string]any) []map[string]any {
	root := h.nodes[entry]
	root.owner = ""
	keep := hierarchy{order: []string{entry}, nodes: map[string]*nodeConfig{entry: root}, children: map[string][]string{"": {entry}}}
	for i := 0; i < len(keep.order); i++ {
		id := keep.order[i]
		children := h.children[id]
		if len(children) == 0 {
			continue
		}
		keep.children[id] = children
		keep.order = append(keep.order, children...)
		for _, child := range children {
			keep.nodes[child] = h.nodes[child]
		}
	}
	*h = keep
	descendant := func(x any) bool {
		id, _ := x.(string)
		return id != entry && h.nodes[id] != nil
	}
	return slices.DeleteFunc(edges, func(e map[string]any) bool {
		return !descendant(e["source"]) && !descendant(e["target"])
	})
}
