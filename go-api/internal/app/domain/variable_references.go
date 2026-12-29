package domain

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// A nil set means every outgoing edge fires together. A branch can select a
// declared handle even when the editor has left that handle unconnected.
func branchHandles(data map[string]any) map[string]bool {
	var handles map[string]bool
	ids := func(value any, key string) map[string]bool {
		out := map[string]bool{}
		items, _ := value.([]any)
		for _, item := range items {
			if id := obj(item)[key]; id != nil {
				out[fmt.Sprint(id)] = true
			}
		}
		return out
	}
	switch data["type"] {
	case "if-else":
		handles = ids(data["cases"], "case_id")
		if _, ok := data["cases"].([]any); !ok {
			handles["true"] = true
		}
		handles["false"] = true
	case "question-classifier":
		handles = ids(data["classes"], "id")
	case "human-input":
		handles = ids(data["user_actions"], "id")
		handles["__timeout"] = true
	case "agent":
		if routes := obj(data["agent_output_routes"]); routes["enabled"] == true {
			handles = ids(routes["routes"], "id")
		}
	}
	if data["error_strategy"] == "fail-branch" {
		if handles == nil {
			handles = map[string]bool{"source": true}
		}
		handles["fail-branch"] = true
	}
	return handles
}

func walkReferences(value any, visit func(string)) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if key == "selector" || strings.HasSuffix(key, "_selector") || key == "value" && v["type"] == "variable" {
				if path, ok := child.([]any); ok && len(path) > 0 {
					visit(text(path[0]))
				}
			}
			walkReferences(child, visit)
		}
	case []any:
		for _, child := range v {
			walkReferences(child, visit)
		}
	case string:
		if !strings.Contains(v, "{{#") {
			return
		}
		for _, part := range engine.ParseTemplate(v) {
			if len(part.Selector) > 0 {
				visit(part.Selector[0])
			}
		}
	}
}

// A choice activates all its targets. Nodes with no branching behavior have
// a single choice, so a parallel sibling cannot run without the producer.
type choice struct {
	source  string
	targets []string
}
type referenceGraph struct {
	entries []string
	out     map[string]map[string]*choice
	in      map[string][]*choice
}

func (g Graph) referenceGraph(nested map[string]bool) referenceGraph {
	r := referenceGraph{out: map[string]map[string]*choice{}, in: map[string][]*choice{}}
	for _, root := range g.roots {
		if !nested[root] {
			r.entries = append(r.entries, root)
		}
	}
	exclusive := map[string]bool{}
	for id, data := range g.nodes {
		if handles := branchHandles(data); handles != nil {
			exclusive[id] = true
			r.out[id] = map[string]*choice{}
			for handle := range handles {
				r.out[id][handle] = &choice{source: id}
			}
		}
	}
	for _, item := range g.edges {
		edge := obj(item)
		source, ok := edge["source"].(string)
		target, valid := edge["target"].(string)
		if !ok || !valid {
			continue
		}
		handle := ""
		if exclusive[source] {
			handle = text(edge["sourceHandle"])
		}
		if r.out[source] == nil {
			r.out[source] = map[string]*choice{}
		}
		group := r.out[source][handle]
		if group == nil {
			group = &choice{source: source}
			r.out[source][handle] = group
		}
		group.targets = append(group.targets, target)
		r.in[target] = append(r.in[target], group)
	}
	return r
}

// Propagate the exclusion backwards. One blocked target disables a whole
// choice, but only losing every choice disables its source. Then traverse
// forward from the remaining entries, ignoring those disabled choices.
func (g referenceGraph) runnableWithout(producer string) map[string]bool {
	blocked := map[*choice]bool{}
	lost := map[string]int{}
	forbidden := map[string]bool{producer: true}
	queue := []string{producer}
	for i := 0; i < len(queue); i++ {
		for _, group := range g.in[queue[i]] {
			if blocked[group] {
				continue
			}
			blocked[group] = true
			id := group.source
			lost[id]++
			if lost[id] == len(g.out[id]) && !forbidden[id] {
				forbidden[id] = true
				queue = append(queue, id)
			}
		}
	}
	seen := map[string]bool{}
	queue = append(queue[:0], g.entries...)
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		if seen[id] || forbidden[id] {
			continue
		}
		seen[id] = true
		for _, group := range g.out[id] {
			if !blocked[group] {
				queue = append(queue, group.targets...)
			}
		}
	}
	return seen
}

// VariableWarning is advisory. Publishing a partially wired graph is allowed.
func (g Graph) VariableWarning() *string {
	nested := map[string]bool{}
	nodes, _ := g.body["nodes"].([]any)
	for _, item := range nodes {
		if _, ok := obj(item)["parentId"].(string); ok {
			nested[text(obj(item)["id"])] = true
		}
	}
	readers := map[string]map[string]bool{}
	for id, data := range g.nodes {
		if nested[id] || data["type"] == "variable-aggregator" || data["type"] == "variable-assigner" {
			continue
		}
		walkReferences(data, func(producer string) {
			switch producer {
			case "", "sys", "env", "conversation", "start":
				return
			}
			if _, ok := g.nodes[producer]; !ok || producer == id || nested[producer] {
				return
			}
			if readers[producer] == nil {
				readers[producer] = map[string]bool{}
			}
			readers[producer][id] = true
		})
	}
	if len(readers) == 0 {
		return nil
	}
	r := g.referenceGraph(nested)
	title := func(id string) string {
		if t := text(g.nodes[id]["title"]); t != "" {
			return t
		}
		return id
	}
	count := 0
	var pairs []string
	for _, producer := range slices.Sorted(maps.Keys(readers)) {
		runnable := r.runnableWithout(producer)
		for _, reader := range slices.Sorted(maps.Keys(readers[producer])) {
			if !runnable[reader] {
				continue
			}
			count++
			if len(pairs) < 10 {
				pairs = append(pairs, fmt.Sprintf(`"%s" ← "%s"`, title(reader), title(producer)))
			}
		}
	}
	if count == 0 {
		return nil
	}
	if count > len(pairs) {
		pairs = append(pairs, fmt.Sprintf("+%d more", count-len(pairs)))
	}
	plural := ""
	if count != 1 {
		plural = "s"
	}
	warning := fmt.Sprintf("%d variable reference%s may read a skipped branch output. Use a Variable Aggregator or a default value — %s.", count, plural, strings.Join(pairs, "; "))
	return &warning
}
