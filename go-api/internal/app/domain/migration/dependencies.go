package migration

import (
	"cmp"
	"strings"
)

const (
	API          = "api_tool"
	WorkflowTool = "workflow_tool"
	MCP          = "mcp_tool"
	Plugin       = "builtin_or_plugin_tool"
)

type Dependency struct {
	Kind, ID, Name, Source string
}

func text(value any) string     { v, _ := value.(string); return v }
func object(value any) Resource { v, _ := value.(Resource); return v }

// The older agent layout wins even when its tool list is empty. Non-list
// placeholders fall through to the nested parameter used by newer DSLs.
func toolConfigs(data Resource) []any {
	if list, ok := data["tools"].([]any); ok {
		return list
	}
	params := object(data["agent_parameters"])
	list, _ := object(params["tools"])["value"].([]any)
	return list
}

func visitConfigs(doc Resource, visit func(node, config Resource, source string)) {
	for _, graph := range []Resource{object(doc["graph"]), object(object(doc["workflow"])["graph"])} {
		nodes, _ := graph["nodes"].([]any)
		for _, raw := range nodes {
			node := object(raw)
			data := object(node["data"])
			if data == nil {
				continue
			}
			visit(node, data, "tool_node")
			for _, entry := range toolConfigs(data) {
				if config := object(entry); config != nil {
					visit(node, config, "agent_node")
				}
			}
		}
	}
}

func dependency(config Resource, source string) Dependency {
	name := text(config["provider_name"])
	id := cmp.Or(text(config["provider_id"]), name, text(config["provider"]))
	kind := Plugin
	switch strings.ToLower(cmp.Or(text(config["provider_type"]), text(config["type"]))) {
	case "api", "custom", API:
		kind = API
	case "workflow", WorkflowTool:
		kind = WorkflowTool
	case "mcp":
		kind = MCP
	}
	return Dependency{Kind: kind, ID: id, Name: name, Source: source}
}

func Discover(doc Resource) []Dependency {
	seen := map[[2]string]bool{}
	out := []Dependency{}
	visitConfigs(doc, func(node, config Resource, source string) {
		kind := text(object(node["data"])["type"])
		if source == "tool_node" && kind != "tool" || source == "agent_node" && kind != "agent" {
			return
		}
		dep := dependency(config, source)
		key := [2]string{dep.Kind, dep.ID}
		if dep.ID != "" && !seen[key] {
			out = append(out, dep)
			seen[key] = true
		}
	})
	return out
}

func Rewrite(doc Resource, ids map[string]string) {
	visitConfigs(doc, func(_, config Resource, _ string) {
		if id := text(config["provider_id"]); id != "" && ids[id] != "" {
			config["provider_id"] = ids[id]
		}
	})
}

func ProviderIDs(manual []string, deps []Dependency, kind string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if id != "" && !seen[id] {
			out = append(out, id)
			seen[id] = true
		}
	}
	for _, id := range manual {
		add(id)
	}
	for _, dep := range deps {
		if dep.Kind != kind {
			continue
		}
		id := dep.ID
		if kind == API && dep.Name != "" {
			id = dep.Name
		}
		add(id)
	}
	return out
}
