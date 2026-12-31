package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// Compile accepts the stored graph object. Empty entry asks the host to
// select the first configured start or trigger in the original node order.
func (c Compiler) Compile(raw []byte, entry string) (*Plan, error) {
	return c.compile(raw, entry, false)
}

var ErrMissingNode = errors.New("node not found")

// CompileNode keeps the selected node and its nested frames only. A draft
// may be incomplete, so unrelated nodes need no registered executor and the
// selected node does not need an incoming edge or a workflow start.
func (c Compiler) CompileNode(raw []byte, id string) (*Plan, error) {
	if id == "" {
		return nil, ErrMissingNode
	}
	return c.compile(raw, id, true)
}

func (c Compiler) compile(raw []byte, entry string, single bool) (*Plan, error) {
	if c.Resolve == nil {
		return nil, errors.New("a node resolver is required")
	}
	var graph struct {
		Nodes []map[string]any `json:"nodes"`
		Edges []map[string]any `json:"edges"`
	}
	if !json.Valid(raw) {
		return nil, errors.New("invalid graph: expected one JSON object")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&graph); err != nil {
		return nil, fmt.Errorf("invalid graph: %w", err)
	}
	if entry == "" {
		if graph.Nodes == nil {
			return nil, errors.New("nodes in workflow graph must be a list")
		}
		for _, node := range graph.Nodes {
			data, _ := node["data"].(map[string]any)
			typ, _ := data["type"].(string)
			if id, ok := node["id"].(string); ok && node["type"] != "custom-note" && c.IsEntry != nil && c.IsEntry(typ) {
				entry = id
				break
			}
		}
		if entry == "" {
			return nil, &graphError{"Unable to determine default root node ID from workflow graph"}
		}
	}
	h, err := normalize(graph.Nodes)
	if err != nil {
		return nil, err
	}
	if single {
		if h.nodes[entry] == nil {
			return nil, ErrMissingNode
		}
		if err := h.validateOwners(); err != nil {
			return nil, err
		}
		graph.Edges = h.isolate(entry, graph.Edges)
	}
	edges, err := h.prepareEdges(graph.Edges)
	if err != nil {
		return nil, err
	}
	// Shared node fields are checked before any executor-specific resolution.
	for i, id := range h.order {
		n := h.nodes[id]
		if n.data == nil {
			return nil, fmt.Errorf("%d.data\n  Field required", i)
		}
		if _, ok := n.data["type"]; !ok {
			return nil, fmt.Errorf("1 validation error for list[NodeConfigDict]\n%d.data.type\n  Field required", i)
		}
		if _, ok := n.data["type"].(string); !ok {
			return nil, fmt.Errorf("%d.data.type\n  Input should be a valid string", i)
		}
		if v, ok := n.data["version"]; ok {
			if _, ok := v.(string); !ok {
				return nil, fmt.Errorf("%d.data.version\n  Input should be a valid string", i)
			}
		}
	}
	frames := map[string]*Plan{"": newPlan(entry)}
	resolved := make(map[string]Node, len(h.nodes))
	for _, id := range h.order {
		raw := h.nodes[id]
		data := raw.data
		stored, ok := data["version"].(string)
		if !ok {
			stored = "1"
		}
		def, err := c.Resolve(data)
		if err != nil {
			return nil, err
		}
		if data["error_strategy"] == "fail-branch" {
			def.Execution = Branch
		}
		encoded, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		title, _ := data["title"].(string)
		n := Node{Definition: def, ID: id, Owner: raw.owner, Title: title, StoredVersion: stored, config: string(encoded)}
		if data["retry_config"] != nil || data["error_strategy"] != nil || data["default_value"] != nil {
			if err := n.readFailurePolicy(); err != nil {
				return nil, fmt.Errorf("node %s: %w", id, err)
			}
		}
		// A single-step debug run applies fallback outputs but never retries
		// the selected operation. Nested graphs retain their own policies.
		if single && id == entry {
			n.failure.retries = 0
		}
		if def.Execution == Container || len(h.children[id]) > 0 {
			root, _ := data["start_node_id"].(string)
			frames[id] = newPlan(root)
			n.child = frames[id]
		}
		n.readSelectors(data)
		resolved[id] = n
	}
	for _, owner := range slices.Sorted(maps.Keys(h.children)) {
		if owner != "" && resolved[owner].Execution != Container {
			return nil, fmt.Errorf("Node '%s' owns child nodes but is not a container", owner)
		}
		for _, id := range h.children[owner] {
			frames[owner].add(resolved[id])
		}
	}
	p := frames[""]
	if _, ok := p.nodes[entry]; !ok {
		return nil, p.validateRoot()
	}
	if err := h.connect(edges, frames); err != nil {
		return nil, err
	}
	if single {
		return p, nil
	}
	if err := p.validateRoot(); err != nil {
		return nil, err
	}
	return p, nil
}
