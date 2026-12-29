package domain

import (
	"encoding/json"
	"strings"
)

type AgentModel struct {
	Plugin   string         `json:"plugin_id"`
	Provider string         `json:"model_provider"`
	Model    string         `json:"model"`
	Settings map[string]any `json:"model_settings"`
}

// ModelSettings maps stable Dify parameters to pydantic-ai settings.
// Provider-specific parameters stay in extra_body and never select credentials.
func (m AgentModel) ModelSettings() map[string]any {
	settings := map[string]any{}
	extra := map[string]any{}
	for key, v := range m.Settings {
		if v == nil {
			continue
		}
		switch key {
		case "temperature", "top_p", "presence_penalty", "frequency_penalty", "max_tokens":
			switch n := v.(type) {
			case int, int64:
				settings[key] = v
			case json.Number:
				if _, err := n.Int64(); err == nil || key != "max_tokens" {
					settings[key] = v
				}
			case float64:
				if key != "max_tokens" || n == float64(int64(n)) {
					settings[key] = n
				}
			}
		case "stop":
			var stop []string
			switch seq := v.(type) {
			case []string:
				stop = seq
			case []any:
				for _, item := range seq {
					if s, ok := item.(string); ok {
						stop = append(stop, s)
					}
				}
			}
			if len(stop) > 0 {
				settings["stop_sequences"] = stop
			}
		default:
			extra[key] = v
		}
	}
	if len(extra) > 0 {
		settings["extra_body"] = extra
	}
	if len(settings) == 0 {
		return nil
	}
	return settings
}

type AgentVariable struct {
	Name, Type string
	Required   bool
	Default    any
}

// AgentSoul contains the stable fields shared by Agent apps and workflow
// nodes. Additional resources require independent resolution by the host.
type AgentSoul struct {
	AppVariables []AgentVariable `json:"app_variables"`
	AppFeatures  map[string]any  `json:"app_features"`
	Model        AgentModel
	Prompt       struct {
		System string `json:"system_prompt"`
	}
	Tools struct {
		Dify []map[string]any `json:"dify_tools"`
		CLI  []map[string]any `json:"cli_tools"`
	}
	Knowledge struct{ Sets, Spaces []map[string]any }
	Env       struct {
		Variables []map[string]any
		Secrets   []map[string]any `json:"secret_refs"`
	}
	Sandbox struct {
		Provider string
		Config   map[string]any
	}
	Skills        []AgentAsset     `json:"config_skills"`
	Files         []AgentAsset     `json:"config_files"`
	Note          string           `json:"config_note"`
	Calls         []map[string]any `json:"call_agents"`
	Temporary     bool             `json:"allow_temporary_agents"`
	Human, Memory map[string]any
}

func ParseAgentSoul(raw string) (AgentSoul, error) {
	soul, err := DecodeAgentConfig(raw)
	if err != nil || soul.Model.Provider == "" || soul.Model.Model == "" || soul.Model.Plugin == "" {
		return AgentSoul{}, ErrAgentRequest
	}
	return soul, nil
}

// DecodeAgentConfig permits editing a draft before a model is configured.
// Runtime dispatch must use ParseAgentSoul, which also requires a model.
func DecodeAgentConfig(raw string) (AgentSoul, error) {
	var soul AgentSoul
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") || !json.Valid([]byte(raw)) || d.Decode(&soul) != nil {
		return AgentSoul{}, ErrAgentRequest
	}
	for _, set := range soul.Knowledge.Sets {
		NormalizeAgentFilter(set)
	}
	tools := soul.Tools.Dify[:0]
	for _, t := range soul.Tools.Dify {
		if t["enabled"] != false {
			tools = append(tools, t)
		}
	}
	soul.Tools.Dify = tools
	if !validateAgentAssets(soul.Skills, true) || !validateAgentAssets(soul.Files, false) {
		return AgentSoul{}, ErrAgentRequest
	}
	return soul, nil
}

func (s AgentSoul) Manifest() map[string]any {
	knowledge := "not_configured"
	switch {
	case len(s.Knowledge.Sets) > 0 && len(s.Knowledge.Spaces) > 0:
		knowledge = "supported_by_legacy_retrieval_and_knowledge_fs_cli"
	case len(s.Knowledge.Sets) > 0:
		knowledge = "supported_by_legacy_retrieval"
	case len(s.Knowledge.Spaces) > 0:
		knowledge = "supported_by_knowledge_fs_cli"
	}
	warnings := []any{}
	for _, section := range []string{"human", "memory"} {
		cfg := s.Human
		if section == "memory" {
			cfg = s.Memory
		}
		for _, v := range cfg {
			if v == nil || v == "" || v == false {
				continue
			}
			if list, ok := v.([]any); ok && len(list) == 0 {
				continue
			}
			warnings = append(warnings, map[string]any{"section": "agent_soul." + section, "code": "agent_backend_layer_not_available", "message": section + " is saved in Agent Soul but is not executed by Agent backend."})
			break
		}
	}
	return map[string]any{"supported": []string{"env", "knowledge", "model", "sandbox", "structured_output", "system_prompt", "tools.cli_tools", "tools.dify_tools", "workflow_context", "workflow_prompt"},
		"reserved": []string{"human", "memory"}, "reserved_status": map[string]any{"human": "reserved_not_executed", "memory": "reserved_not_executed", "knowledge": knowledge, "tools.dify_tools": "supported_when_config_valid", "tools.cli_tools": "supported_by_shell_bootstrap", "env": "supported_by_shell_bootstrap", "sandbox": "forwarded_to_shell_layer_config"}, "unsupported_runtime_warnings": warnings}
}

// Pydantic serializes the Python field name into some stored 1.21.1
// snapshots. Editor and execution payloads use the alias model_config.
func NormalizeAgentFilter(set map[string]any) {
	filter, _ := set["metadata_filtering"].(map[string]any)
	if value, ok := filter["metadata_model_config"]; ok {
		if _, exists := filter["model_config"]; !exists {
			filter["model_config"] = value
			delete(filter, "metadata_model_config")
		}
	}
}
