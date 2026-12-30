package fragment

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
)

func (s *editState) routeIssue(edge Link) string {
	source, target := s.nodes[edge.Source], s.nodes[edge.Target]
	if source == nil || target == nil {
		key := edge.Source
		if source != nil {
			key = edge.Target
		}
		return fmt.Sprintf("Unknown node or alias: %s. Create it or bind_alias.", key)
	}
	routes := handles(*source)
	if len(routes) == 0 {
		routes = []string{"source"}
	}
	if source.Parent != target.Parent || entry(target.Kind()) || target.Kind() == "start" || trigger(target.Kind()) || source.Kind() == "end" || source.Kind() == "loop-end" || s.failures[source.ID] || !slices.Contains(routes, edge.Handle) {
		return fmt.Sprintf("Invalid route %s (%s, %s) -> %s (%s); check scope and branch.", source.ID, edge.Handle, cmp.Or(source.Parent, "root"), target.ID, cmp.Or(target.Parent, "root"))
	}
	return ""
}

func cyclic(links []Link) bool {
	degrees := map[string]int{}
	outgoing := map[string][]string{}
	for _, l := range links {
		if _, ok := degrees[l.Source]; !ok {
			degrees[l.Source] = 0
		}
		degrees[l.Target]++
		outgoing[l.Source] = append(outgoing[l.Source], l.Target)
	}
	var ready []string
	for id, n := range degrees {
		if n == 0 {
			ready = append(ready, id)
		}
	}
	for i := 0; i < len(ready); i++ {
		for _, target := range outgoing[ready[i]] {
			degrees[target]--
			if degrees[target] == 0 {
				ready = append(ready, target)
			}
		}
	}
	return len(ready) != len(degrees)
}

func linkSet(links []Link) map[Link]bool {
	set := make(map[Link]bool, len(links))
	for _, l := range links {
		set[l] = true
	}
	return set
}

func sameNode(a, b *Node) bool {
	return b != nil && a.ID == b.ID && a.Parent == b.Parent && a.Protected == b.Protected && slices.Equal(a.Outputs, b.Outputs) && slices.Equal(a.Handles, b.Handles) && reflect.DeepEqual(a.Data, b.Data)
}

func emptyChanges() Changes {
	return Changes{Nodes: []Node{}, Removed: []string{}, Links: []Link{}, Unlinked: []Link{}, Placements: []Placement{}, Environment: []Variable{}, Conversation: []Variable{}}
}

// Each successful Apply installs a new graph, so the previous graph stays
// immutable until a safe preview or the final result advances the cursor.
func (s *editState) changes(previous *draftGraph, final bool) Changes {
	c := emptyChanges()
	if !final && len(s.deleted) > 0 {
		return c
	}
	old := linkSet(previous.links)
	for _, l := range s.links {
		if !old[l] {
			if !final && s.routeIssue(l) != "" {
				return emptyChanges()
			}
			c.Links = append(c.Links, l)
		}
	}
	if !final && len(c.Links) > 0 && cyclic(s.links) {
		return emptyChanges()
	}
	current := linkSet(s.links)
	for _, edge := range previous.links {
		if !current[edge] {
			c.Unlinked = append(c.Unlinked, edge)
		}
	}
	for _, id := range s.order {
		n := s.nodes[id]
		if !sameNode(n, previous.nodes[id]) {
			c.Nodes = append(c.Nodes, *n)
		}
	}
	for id := range previous.nodes {
		if s.nodes[id] == nil {
			c.Removed = append(c.Removed, id)
		}
	}
	slices.Sort(c.Removed)
	for _, p := range s.placements {
		if s.nodes[p.ID] != nil {
			c.Placements = append(c.Placements, p)
		}
	}
	// Global declarations are append-only during an edit session.
	c.Environment = append(c.Environment, s.environment[len(previous.environment):]...)
	c.Conversation = append(c.Conversation, s.conversation[len(previous.conversation):]...)
	*previous = s.draftGraph
	s.placements = nil
	return c
}
