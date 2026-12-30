package domain

import (
	"maps"
	"slices"
	"strconv"

	"github.com/google/uuid"
)

type ToolTarget struct {
	ProviderID, Name string
	Create           bool
}

// Reserve all destinations before importing any workflow. Bundled tools
// can point forward or call one another. Reuse requires the same provider
// ID in the destination workspace. A name collision alone is not a match.
func PlanWorkflowTools(tools []PackagedTool, existing map[string]string) map[string]ToolTarget {
	taken := map[string]bool{}
	for _, name := range existing {
		taken[name] = true
	}
	targets := map[string]ToolTarget{}
	for _, tool := range tools {
		id := tool.ProviderID
		if name, ok := existing[id]; ok {
			targets[id] = ToolTarget{ProviderID: id, Name: name}
			continue
		}
		name := tool.Name
		for i := 2; taken[name]; i++ {
			name = tool.Name + "_" + strconv.Itoa(i)
		}
		taken[name] = true
		targets[id] = ToolTarget{ProviderID: uuid.NewString(), Name: name, Create: true}
	}
	return targets
}

func (d Document) visitWorkflowTools(visit func(map[string]any, string)) {
	tool := func(item map[string]any) {
		kind, key := item["provider_type"], "provider_id"
		if _, ok := item["provider_type"]; !ok {
			kind, key = item["type"], "provider_name"
		}
		if kind == "workflow" && text(item[key]) != "" {
			visit(item, key)
		}
	}
	if d.Workflow != nil {
		for _, node := range d.Workflow.nodes() {
			switch node["type"] {
			case "tool":
				tool(node)
			case "agent":
				for _, param := range obj(node["agent_parameters"]) {
					for _, raw := range entries(obj(param)["value"]) {
						tool(obj(raw))
					}
				}
			}
		}
	}
	for _, raw := range entries(obj(d.Model["agent_mode"])["tools"]) {
		tool(obj(raw))
	}
}

func (d Document) WorkflowToolIDs() []string {
	seen := map[string]bool{}
	d.visitWorkflowTools(func(item map[string]any, key string) { seen[text(item[key])] = true })
	return slices.Sorted(maps.Keys(seen))
}

func (d Document) RetargetWorkflowTools(targets map[string]ToolTarget) {
	d.visitWorkflowTools(func(item map[string]any, key string) {
		if to, ok := targets[text(item[key])]; ok {
			item[key], item["tool_name"] = to.ProviderID, to.Name
		}
	})
}
