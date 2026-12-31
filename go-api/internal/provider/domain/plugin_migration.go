package domain

import (
	"encoding/json"
	"slices"
)

type PluginInventory struct {
	Tenant  string   `json:"tenant_id"`
	Plugins []string `json:"plugins"`
}

type PluginIDs map[string]struct{}

func (ids PluginIDs) AddProvider(raw string, tool bool) error {
	parse := ModelID
	if tool {
		parse = ToolID
	}
	id, err := parse(raw)
	if err != nil {
		return err
	}
	ids[id.Plugin] = struct{}{}
	return nil
}

func (ids PluginIDs) addTool(kind, provider string) error {
	if kind != "builtin" {
		return nil
	}
	switch provider {
	case "time", "audio", "code", "webscraper":
		return nil
	}
	return ids.AddProvider(provider, true)
}

// Migration reads provider_name for workflow nodes and provider_id for
// legacy Agent tools. They can differ on old installations.
func (ids PluginIDs) AddGraph(raw string) error {
	var graph struct {
		Nodes []struct {
			Data struct {
				Type     string
				Provider string `json:"provider_name"`
				Kind     string `json:"provider_type"`
			}
		}
	}
	if err := json.Unmarshal([]byte(raw), &graph); err != nil {
		return err
	}
	for _, node := range graph.Nodes {
		if node.Data.Type == "tool" {
			if err := ids.addTool(node.Data.Kind, node.Data.Provider); err != nil {
				return err
			}
		}
	}
	return nil
}

func (ids PluginIDs) AddAgent(mode, raw string) error {
	if raw == "" {
		return nil
	}
	var agent struct {
		Enabled  bool
		Strategy string
		Tools    json.RawMessage
	}
	if err := json.Unmarshal([]byte(raw), &agent); err != nil {
		return err
	}
	if mode != "agent-chat" && (!agent.Enabled || (agent.Strategy != "react" && agent.Strategy != "function_call")) {
		return nil
	}
	var tools []json.RawMessage
	if json.Unmarshal(agent.Tools, &tools) != nil {
		return nil
	}
	for _, data := range tools {
		var tool struct {
			Kind       string                     `json:"provider_type"`
			ID         string                     `json:"provider_id"`
			Name       *string                    `json:"tool_name"`
			Params     map[string]json.RawMessage `json:"tool_parameters"`
			Credential *string                    `json:"credential_id"`
			Identifier *string                    `json:"plugin_unique_identifier"`
		}
		// One stale AgentToolEntity does not invalidate its siblings.
		if json.Unmarshal(data, &tool) != nil || tool.Name == nil {
			continue
		}
		_ = ids.addTool(tool.Kind, tool.ID)
	}
	return nil
}

func (ids PluginIDs) Inventory(tenant string) PluginInventory {
	out := PluginInventory{Tenant: tenant, Plugins: make([]string, 0, len(ids))}
	for plugin := range ids {
		out.Plugins = append(out.Plugins, plugin)
	}
	slices.Sort(out.Plugins)
	return out
}
