package domain

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// GraphIssue identifies a repair location in the editable DSL. Locations use
// node and edge IDs when available, but list indexes for malformed entries.
type GraphIssue struct {
	Code     string  `json:"code"`
	Severity string  `json:"severity"`
	NodeID   *string `json:"node_id"`
	Loc      []any   `json:"loc"`
	Message  string  `json:"message"`
}

func graphIssue(code, id, message string, loc ...any) GraphIssue {
	item := GraphIssue{Code: code, Severity: "error", Message: message, Loc: loc}
	if id != "" {
		item.NodeID = &id
	}
	if code == "branch_unconnected" || code == "resource_unavailable" {
		item.Severity = "warning"
	}
	return item
}

func dataLoc(id string, path ...any) []any { return append([]any{"nodes", id, "data"}, path...) }

func graphLiteral(v any) string {
	s, ok := v.(string)
	if !ok {
		return graphString(v)
	}
	if strings.Contains(s, "'") && !strings.Contains(s, "\"") {
		return strconv.Quote(s)
	}
	quoted := strconv.Quote(s)
	return "'" + strings.NewReplacer(`\"`, `"`, "'", `\'`).Replace(quoted[1:len(quoted)-1]) + "'"
}

func diagnosticGraph(raw map[string]any) (Graph, []GraphIssue) {
	g := Graph{body: raw, nodes: map[string]map[string]any{}}
	nodes, ok := raw["nodes"].([]any)
	if !ok {
		return g, []GraphIssue{graphIssue("graph_invalid", "", "graph.nodes must be a list", "nodes")}
	}
	issues := []GraphIssue{}
	invalid := func(id, msg string, loc ...any) {
		issues = append(issues, graphIssue("graph_invalid", id, msg, loc...))
	}
	seen := make(map[string]bool, len(nodes))
	for i, row := range nodes {
		n := obj(row)
		id := text(n["id"])
		switch {
		case n == nil:
			invalid("", "A node must be a mapping", "nodes", i)
		case id == "":
			invalid("", "A node needs a string id", "nodes", i, "id")
		case seen[id]:
			invalid(id, "Node id "+graphLiteral(id)+" is used by more than one node; node ids must be unique", "nodes", i, "id")
		case obj(n["data"]) == nil:
			invalid(id, "The node data must be a mapping", dataLoc(id)...)
		case n["type"] != "custom-note":
			g.order = append(g.order, id)
			g.nodes[id] = diagnosticData(obj(n["data"]))
		}
		seen[id] = true
	}
	g.edges, ok = raw["edges"].([]any)
	if !ok && raw["edges"] != nil {
		invalid("", "graph.edges must be a list", "edges")
	}
	for i, row := range g.edges {
		if obj(row) == nil {
			invalid("", "An edge must be a mapping", "edges", i)
		}
	}
	return g, issues
}

// CheckGraph reports all diagnostics in the same order as the release and
// import checks. Invalid outer structure short-circuits deeper diagnostics.
func CheckGraph(raw map[string]any, mode string) []GraphIssue {
	g, issues := diagnosticGraph(raw)
	if len(issues) > 0 {
		return issues
	}
	for _, id := range g.order {
		typ := text(g.nodes[id]["type"])
		invalid := typ == "answer"
		if mode == "advanced-chat" {
			invalid = typ == "end" || typ == "trigger-plugin" || typ == "trigger-schedule" || typ == "trigger-webhook"
		}
		if invalid {
			issues = append(issues, graphIssue("mode_incompatible", id, fmt.Sprintf("A %s app can't hold a %s node", mode, typ), dataLoc(id, "type")...))
		}
	}
	var missing []GraphIssue
	for _, id := range g.order {
		data := g.nodes[id]
		problems := nodeIssues(id, data)
		issues = append(issues, problems...)
		if len(problems) == 0 {
			missing = append(missing, g.referenceIssues(id)...)
		}

		start := text(data["start_node_id"])
		if (data["type"] == "iteration" || data["type"] == "loop") && start != "" && g.nodes[start] == nil {
			issues = append(issues, graphIssue("container_start_missing", id, "start_node_id "+graphLiteral(start)+" is not in the graph", dataLoc(id, "start_node_id")...))
		}
	}
	issues = append(issues, g.edgeIssues()...)
	issues = append(issues, g.outputIssues()...)
	issues = append(issues, missing...)
	return append(issues, g.toolIssues(issues)...)
}

func (g Graph) edgeIssues() []GraphIssue {
	var issues []GraphIssue
	branches := map[string]map[string]bool{}
	for _, id := range g.order {
		if handles := branchHandles(g.nodes[id]); handles != nil {
			branches[id] = handles
		}
	}
	used := map[[2]string]bool{}
	for i, item := range g.edges {
		edge := obj(item)
		id := strconv.Itoa(i)
		if v, ok := edge["id"]; ok {
			id = graphString(v)
		}
		for _, end := range []string{"source", "target"} {
			if g.nodes[text(edge[end])] == nil {
				msg := "Edge " + end + " " + graphLiteral(edge[end]) + " is not a node"
				issues = append(issues, graphIssue("edge_endpoint_missing", "", msg, "edges", id, end))
			}
		}
		source := text(edge["source"])
		handle := "source"
		if v, ok := edge["sourceHandle"]; ok {
			handle = graphString(v)
		}
		used[[2]string{source, handle}] = true
		if handles := branches[source]; handles != nil && !handles[handle] {
			valid := slices.Sorted(maps.Keys(handles))
			for j, h := range valid {
				valid[j] = graphLiteral(h)
			}
			msg := fmt.Sprintf("sourceHandle %s is not a branch of %s; use one of [%s]", graphLiteral(handle), graphLiteral(source), strings.Join(valid, ", "))
			issues = append(issues, graphIssue("branch_handle_invalid", source, msg, "edges", id, "sourceHandle"))
		}
	}
	for _, id := range g.order {
		for _, h := range slices.Sorted(maps.Keys(branches[id])) {
			if used[[2]string{id, h}] {
				continue
			}
			msg := fmt.Sprintf("Branch %s of %s has no edge; a run that takes it stops there", graphLiteral(h), graphLiteral(id))
			issues = append(issues, graphIssue("branch_unconnected", id, msg, "nodes", id))
		}
	}
	return issues
}

func (g Graph) outputIssues() []GraphIssue {
	type place struct {
		id    string
		index int
	}
	var names []string
	places := map[string][]place{}
	for _, id := range g.order {
		data := g.nodes[id]
		if data["type"] != "end" {
			continue
		}
		outputs, _ := data["outputs"].([]any)
		for index, o := range outputs {
			name := strings.TrimSpace(text(obj(o)["variable"]))
			if name == "" {
				continue
			}
			if places[name] == nil {
				names = append(names, name)
			}
			places[name] = append(places[name], place{id, index})
		}
	}
	var issues []GraphIssue
	for _, name := range names {
		if len(places[name]) <= 1 {
			continue
		}
		msg := "Output " + graphLiteral(name) + " is used by more than one End node output; output names must be unique"
		for _, p := range places[name] {
			issues = append(issues, graphIssue("output_name_duplicate", p.id, msg, dataLoc(p.id, "outputs", p.index, "variable")...))
		}
	}
	return issues
}

// Schema errors take precedence at the same location. Report missing
// configuration before resolving references to other tool nodes.
func (g Graph) toolIssues(existing []GraphIssue) []GraphIssue {
	type field struct{ id, name string }
	seen := map[field]bool{}
	for _, issue := range existing {
		if issue.NodeID != nil && len(issue.Loc) >= 4 {
			var names []string
			for _, name := range issue.Loc[3:] {
				names = append(names, graphString(name))
			}
			seen[field{*issue.NodeID, strings.Join(names, ".")}] = true
		}
	}
	var issues []GraphIssue
	add := func(id, key, message string) {
		if seen[field{id, key}] {
			return
		}
		loc := dataLoc(id)
		for _, part := range strings.Split(key, ".") {
			loc = append(loc, part)
		}
		issues = append(issues, graphIssue("node_data_invalid", id, message, loc...))
	}
	var reuse []string
	for _, id := range g.order {
		data := g.nodes[id]
		if data["type"] != "tool" {
			continue
		}
		if err := validateTool(id, data, false); err != nil {
			methods, _ := obj(data["end_user_auth"])["allowed_credential_types"].([]any)
			if len(methods) == 2 && text(methods[0]) != "" && text(methods[0]) == text(methods[1]) {
				add(id, "end_user_auth.allowed_credential_types", "Value error, Authentication methods must not contain duplicates.")
			}
			continue
		}
		problems := toolConfiguration(data)
		for _, p := range problems {
			add(id, p.field, p.message)
		}
		if len(problems) == 0 && data["credential_source"] == "reuse_node" {
			reuse = append(reuse, id)
		}
	}
	for _, id := range reuse {
		if msg := g.reuseProblem(id, g.nodes[id]); msg != "" {
			add(id, "reuse_node_id", msg)
		}
	}
	return issues
}
