package fragment

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

// Editor holds only the request's working graph. A published preview is a
// cursor for incremental patches, never a write to the stored workflow.
type Editor struct {
	editState
	published draftGraph
	original  map[string]bool
}

func NewEditor(d Draft, opts EditorOptions) (*Editor, error) {
	s, err := beginEdits(d, opts)
	if err != nil {
		return nil, err
	}
	if s.malformed() {
		return nil, errtext.New("Malformed initial canvas data.")
	}
	e := &Editor{editState: s, published: s.draftGraph, original: map[string]bool{}}
	for _, issue := range s.issues(nil) {
		e.original[issue] = true
	}
	return e, nil
}

func (e *Editor) Issues() []string {
	if e.malformed() {
		return []string{"Malformed node configuration. Inspect the changed node schemas and update the draft."}
	}
	return e.issues(e.original)
}
func (e *Editor) Validate() Object           { return Object{"issues": e.Issues()} }
func (e *Editor) Changes(final bool) Changes { return e.changes(&e.published, final) }

type checker struct {
	*editState
	incoming          incoming
	outgoing          map[string][]Link
	roots             map[string]bool
	endNames          map[string]bool
	conversationTypes map[string]string
	environmentNames  map[string]bool
	ports             map[string]ports
	original          map[string]bool
	problems          []string
}

func (c *checker) add(format string, args ...any) {
	if c.full() {
		return
	}
	issue := fmt.Sprintf(format, args...)
	if c.original != nil {
		if c.original[issue] {
			return
		}
		issue = fmt.Sprintf("%.400s", issue)
	}
	c.problems = append(c.problems, issue)
}
func (c *checker) full() bool { return c.original != nil && len(c.problems) >= issueLimit }

func (s *editState) issues(original map[string]bool) []string {
	c := checker{editState: s, incoming: s.incoming(), outgoing: map[string][]Link{}, roots: map[string]bool{}, endNames: map[string]bool{},
		conversationTypes: map[string]string{}, environmentNames: map[string]bool{}, ports: map[string]ports{}, original: original, problems: []string{}}
	for _, v := range s.conversation {
		c.conversationTypes[v.Name] = v.Type
	}
	for _, v := range s.environment {
		c.environmentNames[v.Name] = true
	}
	for _, edge := range s.links {
		if issue := s.routeIssue(edge); issue != "" {
			c.add("%s", issue)
		}
		c.outgoing[edge.Source] = append(c.outgoing[edge.Source], edge)
	}
	terminal := "end"
	if s.chat {
		terminal = "answer"
	}
	var started, finished, created bool
	for id, n := range s.nodes {
		kind := n.Kind()
		if kind == "start" || trigger(kind) {
			c.roots[id] = true
		}
		started = started || kind == "start"
		finished = finished || kind == terminal
		created = created || s.created[id]
		c.ports[id] = outputs(*n)
	}
	cleared := len(s.deleted) > 0 && len(s.nodes) == len(c.roots)
	if len(c.roots) > 0 && !cleared && !finished {
		c.add("Missing %s output.", terminal)
	}
	if len(c.roots) > 1 && started {
		c.add("Start cannot coexist with another Start or trigger.")
	}
	if len(c.roots) == 0 && created {
		c.add("A workflow requires an entry. Use input on the Start placeholder or create a trigger.")
	}
	for _, id := range s.order {
		if c.full() {
			break
		}
		n := s.nodes[id]
		above := c.scope(n)
		c.branches(n)
		c.settings(n)
		c.references(n, above)
	}
	return c.problems
}

func (c *checker) scope(n *Node) map[string]bool {
	id := n.ID
	above := c.incoming.ancestors(id)
	if above[id] {
		c.add("Cycle through %s. Unlink the back edge.", id)
	}
	if n.Parent != "" {
		p := c.nodes[n.Parent]
		if p == nil || !container(p.Kind()) {
			c.add("Invalid parent for %s.", id)
		} else if !entry(n.Kind()) && !above[text(p.Data["start_node_id"])] {
			c.add("%s is unreachable from %s.start.", id, n.Parent)
		}
		maps.Copy(above, c.incoming.ancestors(n.Parent))
		above[n.Parent] = true
	} else if len(c.roots) > 0 && !c.roots[id] {
		reachable := false
		for key := range c.roots {
			if above[key] {
				reachable = true
				break
			}
		}
		if !reachable {
			c.add("%s is unreachable from Start.", id)
		}
	}
	if container(n.Kind()) {
		first := c.nodes[text(n.Data["start_node_id"])]
		if first == nil || first.Parent != id || first.Kind() != n.Kind()+"-start" {
			c.add("Invalid automatic entry for %s.", id)
		} else if len(c.outgoing[first.ID]) == 0 {
			c.add("%s: connect the automatic entry to the first child.", id)
		}
	}
	return above
}

func (c *checker) branches(n *Node) {
	id := n.ID
	decision := n.Kind() == "if-else" || n.Kind() == "question-classifier"
	var routes []string
	switch {
	case decision || n.Kind() == "human-input":
		routes = handles(*n)
	case n.Data["error_strategy"] == "fail-branch":
		routes = []string{"fail-branch"}
	default:
		return
	}
	seen := map[string]bool{}
	for _, handle := range routes {
		seen[handle] = true
	}
	if decision && (len(routes) == 0 || seen[""] || len(seen) != len(routes)) {
		c.add("%s: missing or duplicate branch handles.", id)
	}
	outgoing := c.outgoing[id]
	connected := map[string]bool{}
	targets := map[string]bool{}
	for _, l := range outgoing {
		connected[l.Handle] = true
		targets[l.Target] = true
	}
	for _, h := range routes {
		if h != "" && !connected[h] {
			c.add("%s: branch '%s' has no outgoing connection.", id, h)
		}
	}
	if !decision {
		return
	}
	bypass := false
	for _, prev := range c.incoming[id] {
		for _, other := range c.outgoing[prev] {
			if targets[other.Target] {
				bypass = true
				break
			}
		}
		if bypass {
			break
		}
	}
	for _, route := range outgoing {
		if !c.failures[route.Target] {
			continue
		}
		if !slices.ContainsFunc(outgoing, func(l Link) bool { return l.Handle != route.Handle && !c.failures[l.Target] }) {
			c.add("%s: failure requires a separate success branch.", id)
		}
		if slices.ContainsFunc(outgoing, func(l Link) bool { return l.Handle == route.Handle && l.Target != route.Target }) {
			c.add("%s: failure branch also reaches success.", id)
		}
		if bypass {
			c.add("%s: connection bypasses the decision.", id)
		}
	}
}

func truth(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case Object:
		return len(x) > 0
	case json.Number:
		f, _ := x.Float64()
		return f != 0
	case int:
		return x != 0
	case float64:
		return x != 0
	case bool:
		return x
	}
	return true
}
func (c *checker) settings(n *Node) {
	id, d := n.ID, n.Data
	switch n.Kind() {
	case "knowledge-retrieval":
		if !truth(d["dataset_ids"]) {
			c.add("%s: select at least one knowledge base in dataset_ids (use search_knowledge_bases).", id)
		}
	case "end":
		if !truth(d["outputs"]) {
			c.add("%s: bind at least one output.", id)
		}
		for _, out := range list(d["outputs"]) {
			name := text(obj(out)["variable"])
			if name == "" {
				continue
			}
			if c.endNames[name] {
				c.add(`%s: duplicate End output variable '%s'. Use kind="update" with node_type="end" and id="%s" to rename it in config.outputs.`, id, name, id)
			}
			c.endNames[name] = true
		}
	case "answer":
		if !truth(d["answer"]) {
			c.add("%s: configure the reply.", id)
		}
	case "iteration":
		if !truth(d["iterator_selector"]) || !truth(d["output_selector"]) {
			c.add("%s: supply both iteration selectors.", id)
		}
	case "loop":
		if !truth(d["loop_count"]) {
			c.add("%s: supply a bounded loop count.", id)
		}
	case "tool":
		if c.created[id] {
			for _, p := range list(d["paramSchemas"]) {
				param := obj(p)
				name := text(param["name"])
				if _, ok := obj(d["tool_parameters"])[name]; truth(param["required"]) && param["form"] == "llm" && !ok {
					c.add("%s: missing tool input %s.", id, name)
				}
			}
		}
	}
	if typ, ok := nodeTypes[n.Kind()]; ok && (c.created[id] || c.edited[id]) {
		issues := typ.SettingErrors(d)
		for _, issue := range issues[:min(3, len(issues))] {
			parts := []string{}
			for _, part := range issue.Location {
				parts = append(parts, fmt.Sprint(part))
			}
			c.add("%s (%s): %s %s. Use update.", id, n.Kind(), strings.Join(parts, "."), issue.Type)
		}
	}
}

func (s *editState) malformed() bool {
	for _, n := range s.nodes {
		var key string
		switch n.Kind() {
		case "if-else":
			key = "cases"
		case "question-classifier":
			key = "classes"
		case "loop":
			key = "loop_variables"
		case "assigner":
			key = "items"
		default:
			continue
		}
		raw := n.Data[key]
		if truth(raw) && list(raw) == nil {
			return true
		}
		for _, v := range list(raw) {
			if obj(v) == nil {
				return true
			}
			if key == "loop_variables" {
				if _, ok := obj(v)["label"].(string); !ok {
					return true
				}
			}
		}
	}
	return false
}
