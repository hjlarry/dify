package domain

import (
	"encoding/json"
	"strings"
)

// AgentTool captures a persisted operation or a provider-wide selection.
// Runtime parameters stay detached from the LLM-visible declaration.
type AgentTool struct {
	Provider    string         `json:"provider_type"`
	ID          string         `json:"provider_id"`
	Name        string         `json:"tool_name"`
	Description string         `json:"description"`
	Kind        string         `json:"credential_type"`
	Credential  string         `json:"credential_id"`
	Parameters  map[string]any `json:"runtime_parameters"`
	Maximum     *int           `json:"max_calls_per_run"`
}

func parseAgentTool(raw map[string]any) (AgentTool, error) {
	var config struct {
		AgentTool
		ProviderName string               `json:"provider_name"`
		Plugin       string               `json:"plugin_id"`
		Short        string               `json:"provider"`
		Alias        string               `json:"name"`
		Ref          *struct{ ID string } `json:"credential_ref"`
		Legacy       map[string]any       `json:"tool_parameters"`
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return AgentTool{}, ErrAgentRequest
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if d.Decode(&config) != nil {
		return AgentTool{}, ErrAgentRequest
	}
	t := config.AgentTool
	if t.ID == "" {
		t.ID = config.ProviderName
	}
	if t.ID == "" && config.Plugin != "" && config.Short != "" {
		t.ID = config.Plugin + "/" + config.Short
	}
	if config.Ref != nil {
		t.Credential = config.Ref.ID
	}
	if t.Parameters == nil {
		t.Parameters = config.Legacy
	}
	if t.Parameters == nil {
		t.Parameters = map[string]any{}
	}
	for k, v := range t.Parameters {
		if item, ok := v.(map[string]any); ok {
			marker := "model-selector"
			if _, ok := item["app_id"]; ok {
				marker = "app-selector"
			}
			if item["type"] == marker {
				delete(item, "type")
				t.Parameters[k] = item
			}
		}
	}
	if t.Kind == "" {
		t.Kind = "api-key"
	}
	if t.ID == "" || config.Alias != "" && config.Alias != t.Name || t.Maximum != nil && (t.Name == "" || *t.Maximum <= 0) || strings.ContainsAny(t.ID+t.Name, "\r\n\x00") {
		return AgentTool{}, ErrAgentRequest
	}
	switch t.Provider {
	case "plugin", "builtin", "api", "workflow", "mcp":
	default:
		return AgentTool{}, ErrAgentRequest
	}
	switch t.Kind {
	case "api-key", "oauth2":
		if t.Credential == "" && t.Provider != "api" && t.Provider != "workflow" {
			return AgentTool{}, ErrAgentRequest
		}
	case "unauthorized":
	default:
		return AgentTool{}, ErrAgentRequest
	}
	return t, nil
}

type AgentOperations struct {
	ID    string
	Names []string
}

// Provider-wide entries retain provider order but never override an explicit
// per-operation selection, even if the explicit entry occurs later.
func (s AgentSoul) AgentTools(list func(AgentTool) (AgentOperations, error)) ([]AgentTool, error) {
	type key struct{ kind, id string }
	providers := map[key]AgentOperations{}
	explicit := map[key]map[string]bool{}
	var enabled []AgentTool
	for _, raw := range s.Tools.Dify {
		if raw["enabled"] == false {
			continue
		}
		t, err := parseAgentTool(raw)
		if err != nil {
			return nil, err
		}
		k := key{t.Provider, t.ID}
		if t.Name == "" || t.Provider == "mcp" {
			info, ok := providers[k]
			if !ok {
				if list == nil {
					return nil, ErrAgentBinding
				}
				info, err = list(t)
				if err != nil {
					return nil, err
				}
				if info.ID == "" || len(info.Names) == 0 {
					return nil, ErrAgentBinding
				}
				providers[k] = info
			}
			t.ID, k.id = info.ID, info.ID
			providers[k] = info
		}
		if t.Name != "" {
			if explicit[k] == nil {
				explicit[k] = map[string]bool{}
			}
			explicit[k][t.Name] = true
		}
		enabled = append(enabled, t)
	}
	var tools []AgentTool
	names := map[string]bool{}
	for _, t := range enabled {
		k := key{t.Provider, t.ID}
		operations := []string{t.Name}
		if t.Name == "" {
			operations = providers[k].Names
		}
		for _, name := range operations {
			op := t
			if op.Name == "" {
				if explicit[k][name] {
					continue
				}
				op.Name, op.Parameters = name, map[string]any{}
			}
			if name == "" || names[name] {
				return nil, ErrAgentRequest
			}
			names[name] = true
			tools = append(tools, op)
		}
	}
	return tools, nil
}
