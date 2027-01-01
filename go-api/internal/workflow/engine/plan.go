// Package engine compiles and runs workflow graphs without host services.
package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type Execution string

const (
	Executable Execution = "executable"
	Root       Execution = "root"
	Response   Execution = "response"
	Branch     Execution = "branch"
	Container  Execution = "container"
)

// Definition describes the executor selected by the host. A persisted format
// version may differ from the selected implementation version.
type Definition struct {
	Type, Version string
	Execution     Execution
	Retryable     bool
	// WaitType identifies a host-managed wait supported by this executor.
	WaitType string
}

type Compiler struct {
	IsEntry func(typ string) bool
	Resolve func(data map[string]any) (Definition, error)
}

type Node struct {
	Definition
	ID, Owner, Title, StoredVersion string
	config                          string
	template                        []Segment
	selectors                       []Selector
	writes                          [][2]string
	child                           *Plan
	failure                         failurePolicy
}

// Decode reads the immutable configuration into a node's typed settings.
// Preserve integer and float literals in fields of unknown type.
func (n Node) Decode(dst any) error {
	d := json.NewDecoder(strings.NewReader(n.config))
	d.UseNumber()
	return d.Decode(dst)
}

// Data returns a private copy of all node fields, including extra editor fields.
// Keeping only immutable JSON in the plan prevents host dependencies or mutable
// maps from being shared between executor instances.
func (n Node) Data() map[string]any {
	var data map[string]any
	if err := n.Decode(&data); err != nil {
		return nil
	}
	return data
}

func (n Node) Selectors() []Selector {
	out := make([]Selector, len(n.selectors))
	for i, s := range n.selectors {
		out[i] = slices.Clone(s)
	}
	return out
}
func (n Node) Template() []Segment {
	out := slices.Clone(n.template)
	for i := range out {
		out[i].Selector = slices.Clone(out[i].Selector)
	}
	return out
}

// Child validates its entry when the frame is materialized. The parent may
// never take this branch. Structural edge and scope errors fail at compile time.
func (n Node) Child() (*Plan, error) {
	if n.child == nil {
		return nil, fmt.Errorf("node %q has no child graph", n.ID)
	}
	if err := n.child.validateRoot(); err != nil {
		return nil, err
	}
	return n.child, nil
}

type Edge struct {
	ID, Source, Target, SourceHandle string
}

// Plan is a single frame. All traversal state lives outside it. Ordered slices
// retain DSL order even where several edges have the same endpoints.
type Plan struct {
	legacyEdges        map[string]string
	root               string
	nodes              map[string]Node
	order              []string
	edges              []Edge
	incoming, outgoing map[string][]Edge
	responses          []string
	dependencies       map[string]map[[2]string]bool
}

func newPlan(root string) *Plan {
	return &Plan{root: root, nodes: make(map[string]Node), incoming: make(map[string][]Edge), outgoing: make(map[string][]Edge), dependencies: make(map[string]map[[2]string]bool)}
}
func (p *Plan) RootID() string              { return p.root }
func (p *Plan) Node(id string) (Node, bool) { n, ok := p.nodes[id]; return n, ok }
func (p *Plan) NodeIDs() []string           { return slices.Clone(p.order) }
func (p *Plan) Edges() []Edge               { return slices.Clone(p.edges) }
func (p *Plan) Incoming(id string) []Edge   { return slices.Clone(p.incoming[id]) }
func (p *Plan) Outgoing(id string) []Edge   { return slices.Clone(p.outgoing[id]) }
func (p *Plan) Responses() []string         { return slices.Clone(p.responses) }

// BlocksResponse reports whether traversal must observe a taken edge from
// source before following it for the given response. Data outputs can stream
// early while branches, container results and relevant writes require a decision.
func (p *Plan) BlocksResponse(source, response string) bool {
	n := p.nodes[source]
	switch n.Execution {
	case Branch, Container, Response:
		return true
	}
	for _, s := range n.writes {
		if p.dependencies[response][s] {
			return true
		}
	}
	return false
}

func (p *Plan) validateRoot() error {
	if len(p.order) == 0 {
		return &graphError{"Graph must have at least one node"}
	}
	n, ok := p.nodes[p.root]
	if !ok {
		return &graphError{fmt.Sprintf("Root node id %s not found in the graph", p.root)}
	}
	if n.Execution != Root && n.Type != "iteration-start" && n.Type != "loop-start" {
		return issue("INVALID_ROOT", n.ID, "Root node '%s' must declare execution type 'root'.", n.ID)
	}
	return nil
}

// graphError preserves Graphon's plain diagnostics for graph failures
// without a structured issue code or node ID.
type graphError struct{ message string }

func (e *graphError) Error() string { return e.message }

type Issue struct{ Code, NodeID, Message string }
type ValidationError struct{ Issues []Issue }

func (e *ValidationError) Error() string {
	lines := make([]string, len(e.Issues))
	for i, v := range e.Issues {
		lines[i] = "[" + v.Code + "] " + v.Message
	}
	return strings.Join(lines, "; ")
}
func issue(code, nodeID, format string, args ...any) error {
	return &ValidationError{[]Issue{{code, nodeID, fmt.Sprintf(format, args...)}}}
}

// Namespaces includes descendant nodes. An iteration can inherit their old
// values, but may never propagate them as host assignments.
func (p *Plan) Namespaces() []string {
	out := p.NodeIDs()
	for _, id := range p.order {
		if child := p.nodes[id].child; child != nil {
			out = append(out, child.Namespaces()...)
		}
	}
	return out
}
