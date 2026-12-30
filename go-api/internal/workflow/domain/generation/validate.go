package generation

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

func problem(id, code, format string, args ...any) Issue {
	e := Issue{Code: code, Detail: fmt.Sprintf(format, args...)}
	if id != "" {
		e.NodeID = &id
	}
	return e
}

// Issues follows the generator contract: return the entire repairable
// graph with ordered diagnostics. Runtime compilation is a separate gate.
func (g Graph) Issues(mode string, installed []Tool) []Issue {
	if len(g.Nodes) == 0 {
		return []Issue{problem("", "INVALID_SCHEMA", "Generated graph has no nodes")}
	}
	var issues []Issue
	types := map[string]int{}
	byID := map[string]Object{}
	degree := map[string]int{}
	counts := nameCounts(g.Nodes, "id")
	for _, n := range g.Nodes {
		id := text(n["id"])
		types[text(obj(n["data"])["type"])]++
		if id == "" {
			continue
		}
		if counts[id] > 1 && byID[id] == nil {
			issues = append(issues, problem(id, "DUPLICATE_NODE_ID", "Duplicate node id %s (%d nodes share it)", repr(id), counts[id]))
		}
		byID[id] = n
		degree[id] = 0
	}
	if types["start"] != 1 {
		issues = append(issues, problem("", "MISSING_START", "Workflow must have exactly one 'start' node (found %d)", types["start"]))
	}
	terminal := "end"
	if mode == "advanced-chat" {
		terminal = "answer"
	}
	if types[terminal] == 0 {
		issues = append(issues, problem("", "MISSING_TERMINAL", "Workflow must end with at least one '%s' node", terminal))
	}
	var cycles []Issue
	for _, e := range g.Edges {
		for _, key := range []string{"source", "target"} {
			if id := text(e[key]); byID[id] == nil {
				issues = append(issues, problem("", "DANGLING_EDGE", "Edge %s node not found: %s", key, repr(id)))
			}
		}
		if id := text(e["source"]); id != "" && byID[id] != nil && id == e["target"] {
			cycles = append(cycles, problem(id, "GRAPH_CYCLE", "Node %s has an edge pointing at itself", repr(id)))
		}
	}
	issues = append(issues, cycles...)
	g.layers(degree)
	var trapped []string
	for id, count := range degree {
		if count > 0 {
			trapped = append(trapped, id)
		}
	}
	if len(trapped) > 0 {
		slices.Sort(trapped)
		issues = append(issues, problem("", "GRAPH_CYCLE", "Workflow graph contains a cycle; affected nodes: %s", strings.Join(trapped, ", ")))
	}
	issues = append(issues, g.containerIssues(byID)...)
	if installed != nil {
		issues = append(issues, g.toolIssues(installed)...)
	}
	issues = append(issues, g.branchIssues()...)
	issues = append(issues, g.bodyIssues()...)
	issues = append(issues, g.referenceIssues(mode, byID)...)
	return append(issues, g.conditionIssues(counts)...)
}

func parentID(n Object) string { return cmp.Or(text(obj(n["data"])["parentId"]), text(n["parentId"])) }

func (g Graph) containerIssues(byID map[string]Object) []Issue {
	var issues []Issue
	containers := map[string]bool{}
	var order []string
	for _, n := range g.Nodes {
		id, data := text(n["id"]), obj(n["data"])
		if data["type"] == "iteration" || data["type"] == "loop" {
			if _, ok := containers[id]; !ok {
				order = append(order, id)
			}
			containers[id] = false
		}
		for _, key := range []string{"start_node_id", "iteration_id", "loop_id", "parentId"} {
			if v := text(data[key]); v != "" && byID[v] == nil {
				issues = append(issues, problem(id, "UNKNOWN_NODE_REFERENCE", "Node %s field %s references unknown node: %s", repr(id), repr(key), repr(v)))
			}
		}
		if v := text(n["parentId"]); v != "" && byID[v] == nil {
			issues = append(issues, problem(id, "UNKNOWN_NODE_REFERENCE", "Node %s parentId references unknown node: %s", repr(id), repr(v)))
		}
	}
	for _, n := range g.Nodes {
		parent := parentID(n)
		if parent == "" {
			continue
		}
		if _, ok := containers[parent]; ok {
			if kind := obj(n["data"])["type"]; kind != "iteration-start" && kind != "loop-start" {
				containers[parent] = true
			}
		} else if byID[parent] != nil {
			id := text(n["id"])
			issues = append(issues, problem(id, "INVALID_CONTAINER", "Node %s parentId %s is not an iteration or loop node", repr(id), repr(parent)))
		}
	}
	for _, id := range order {
		if !containers[id] {
			issues = append(issues, problem(id, "INVALID_CONTAINER", "Container node %s has no child nodes", repr(id)))
		}
	}
	for _, n := range g.Nodes {
		id := text(n["id"])
		seen := map[string]bool{id: true}
		for range 64 {
			parent := parentID(n)
			if parent == "" {
				break
			}
			if seen[parent] {
				issues = append(issues, problem(id, "INVALID_CONTAINER", "Cycle detected in parentId chain at node %s", repr(id)))
				break
			}
			seen[parent] = true
			n = byID[parent]
		}
	}
	return issues
}

func (g Graph) toolIssues(installed []Tool) []Issue {
	var issues []Issue
	known := map[[2]string]bool{}
	for _, t := range installed {
		known[[2]string{t.Provider, t.Name}] = true
	}
	for _, n := range g.Nodes {
		data, id := obj(n["data"]), text(n["id"])
		if data["type"] != "tool" {
			continue
		}
		key := selectorKey(data)
		if key.provider == "" || key.name == "" {
			issues = append(issues, problem(id, "UNKNOWN_TOOL", "Tool node %s missing provider / tool name", repr(id)))
		} else if !known[[2]string{key.provider, key.name}] {
			issues = append(issues, problem(id, "UNKNOWN_TOOL", "Tool %s/%s is not installed for this tenant", key.provider, key.name))
		}
	}
	return issues
}

func (g Graph) branchIssues() []Issue {
	var issues []Issue
	outgoing := map[string][]Object{}
	for _, e := range g.Edges {
		s := text(e["source"])
		outgoing[s] = append(outgoing[s], e)
	}
	for _, n := range g.Nodes {
		id := text(n["id"])
		handles := declaredBranches(obj(n["data"])).handles
		if len(handles) == 0 {
			continue
		}
		for _, e := range outgoing[id] {
			h := sourceHandle(e)
			if !slices.Contains(handles, h) {
				issues = append(issues, problem(id, "INVALID_BRANCH_HANDLE", "Edge %s -> %s uses handle %s, which the branch node does not declare; it declares [%s]", id, text(e["target"]), repr(h), quotedNames(handles, "")))
			}
		}
	}
	return issues
}

func (g Graph) bodyIssues() []Issue {
	var issues []Issue
	for _, n := range g.Nodes {
		data, id := obj(n["data"]), text(n["id"])
		if data["type"] != "http-request" {
			continue
		}
		body := obj(data["body"])
		switch kind := text(body["type"]); kind {
		case "binary", "json", "raw-text":
			count := 0
			switch items := body["data"].(type) {
			case string:
				if items != "" {
					count = 1
				}
			case []any:
				count = len(items)
			case []Object:
				count = len(items)
			}
			if count != 1 {
				issues = append(issues, problem(id, "INVALID_HTTP_BODY", "http-request %s body must have exactly one item (one template holding the whole payload); node %s has %d items", kind, repr(id), count))
			}
		}
	}
	return issues
}

func (g Graph) conditionIssues(counts map[string]int) []Issue {
	var issues []Issue
	producers := map[string]bool{}
	for _, n := range g.Nodes {
		if id := text(n["id"]); id != "" && counts[id] == 1 && nativeHTTP(obj(n["data"])) {
			producers[id] = true
		}
	}
	for _, n := range g.Nodes {
		data, id := obj(n["data"]), text(n["id"])
		if data["type"] != "if-else" {
			continue
		}
		check := func(prefix string, group Object) {
			for i, c := range objects(group["conditions"]) {
				sel, _ := c["variable_selector"].([]any)
				op := text(c["comparison_operator"])
				if len(sel) != 2 || !producers[text(sel[0])] || sel[1] != "status_code" || op != "is" && op != "is not" {
					continue
				}
				source := []rune(text(sel[0]))
				encoded, _ := pyjson.CompactASCII(string(source[:min(160, len(source))]))
				issues = append(issues, problem(id, "INVALID_SCHEMA", "%sconditions.%d.comparison_operator: native HTTP producer %s status_code is number; operator %s is incompatible. Numeric equality uses = or ≠; numeric literals use wire text. Native null/empty/existence unary predicates remain supported.", prefix, i, encoded, repr(op)))
			}
		}
		if data["cases"] == nil {
			check("", data)
		}
		for j, c := range objects(data["cases"]) {
			check(fmt.Sprintf("cases.%d.", j), c)
		}
	}
	return issues
}

func (g Graph) referenceIssues(mode string, byID map[string]Object) []Issue {
	var issues []Issue
	for _, r := range g.runtimeReferences() {
		id, name := r[0], r[1]
		if mode == "advanced-chat" && id == "sys" {
			continue
		}
		if byID[id] == nil {
			issues = append(issues, problem(id, "UNKNOWN_NODE_REFERENCE", "Reference {#%s.%s#} points at unknown node %s", id, name, repr(id)))
			continue
		}
		data := obj(byID[id]["data"])
		if declares(data, name) {
			continue
		}
		detail := fmt.Sprintf("Reference {#%s.%s#} not declared on node %s", id, name, repr(id))
		if nativeAPI(data) {
			detail += "; native api tools expose only the standard roots text, files, json. The json output is an array of message payloads, not named response fields; text is scalar. Pass the whole json or text envelope to a native Code node, explicitly parse and validate the response there, and declare typed outputs before consuming business fields."
		} else if simpleCode(data) {
			detail += "; builtin/code/simple_code exposes only the standard roots text, files, json. Printed JSON remains scalar text and does not declare named fields. Use a native Code node with declared typed outputs (for example boolean valid and array items), or explicitly parse the text into declared typed outputs before consuming those fields."
		}
		issues = append(issues, Issue{Code: "UNRESOLVED_REFERENCE", Detail: detail, NodeID: &id})
	}
	return issues
}
