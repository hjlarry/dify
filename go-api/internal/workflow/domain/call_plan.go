package domain

import (
	"bytes"
	"encoding/json"
	"maps"
)

type TemporaryGrant struct {
	Name         string         `json:"name"`
	Config       map[string]any `json:"config"`
	Credential   string         `json:"credential_id"`
	Connection   string         `json:"connection_id"`
	Installation string         `json:"plugin_installation"`
}

type TemporaryConfig struct {
	Snapshot string `json:"-"`
	Model    struct {
		AgentModel
		Window     *int64   `json:"context_window_tokens"`
		Modalities []string `json:"supported_modalities"`
	} `json:"model"`
	Provider   string           `json:"source_model_provider"`
	Origin     string           `json:"invoke_from"`
	Mode       string           `json:"agent_mode"`
	Workflow   string           `json:"workflow_id"`
	Node       string           `json:"node_id"`
	Tools      []TemporaryGrant `json:"tools"`
	Knowledge  map[string]any   `json:"knowledge"`
	Filesystem map[string]any   `json:"knowledge_fs"`
	Spaces     []map[string]any `json:"knowledge_spaces"`
	Shell      map[string]any   `json:"shell"`
	Skills     []struct {
		Name string `json:"name"`
		ID   string `json:"archive_id"`
	} `json:"skills"`
	Descriptions []map[string]any `json:"skill_descriptions"`
}

func ParseTemporaryConfig(snapshot string, data map[string]any) (*TemporaryConfig, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, ErrCallCapture
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	v := TemporaryConfig{Snapshot: snapshot}
	if decoder.Decode(&v) != nil || !CallUUID(snapshot) || v.Model.Model == "" || v.Model.Provider == "" || v.Model.Plugin == "" ||
		v.Provider == "" || v.Origin == "" || v.Shell == nil || v.Tools == nil || v.Skills == nil || len(v.Descriptions) != len(v.Skills) {
		return nil, ErrCallCapture
	}
	switch v.Mode {
	case "agent_app":
		if v.Workflow != "" || v.Node != "" {
			return nil, ErrCallCapture
		}
	case "workflow_run", "single_step":
		if !CallUUID(v.Workflow) || v.Node == "" {
			return nil, ErrCallCapture
		}
	default:
		return nil, ErrCallCapture
	}
	seen := map[string]bool{}
	for i, asset := range v.Skills {
		if !ValidAssetName(asset.Name, true) || seen[asset.Name] || !CallUUID(asset.ID) || v.Descriptions[i]["name"] != asset.Name {
			return nil, ErrCallCapture
		}
		seen[asset.Name] = true
	}
	return &v, nil
}

// Soul reconstructs only the declarations needed to resolve fresh authority.
// Do not use a mutable parent snapshot, prompt, CLI token or config assets.
func (v *TemporaryConfig) Soul() (AgentSoul, error) {
	s := AgentSoul{Model: v.Model.AgentModel}
	s.Model.Provider = v.Provider
	for _, grant := range v.Tools {
		item := maps.Clone(grant.Config)
		if item == nil || grant.Name == "" || grant.Connection != "" {
			return AgentSoul{}, ErrToolGrantChanged
		}
		if grant.Credential != "" {
			item["credential_ref"] = map[string]any{"id": grant.Credential}
		}
		s.Tools.Dify = append(s.Tools.Dify, item)
	}
	return s, nil
}

const ErrToolGrantChanged CallError = "temporary_tool_authority_changed"

func (v *TemporaryConfig) CheckGrants(resolved []map[string]any) error {
	if len(v.Tools) != len(resolved) {
		return ErrToolGrantChanged
	}
	grants := map[string]TemporaryGrant{}
	for _, grant := range v.Tools {
		grants[grant.Name] = grant
	}
	for _, item := range resolved {
		name, _ := item["name"].(string)
		g, ok := grants[name]
		if !ok || !g.matches(item) {
			return ErrToolGrantChanged
		}
		delete(grants, name)
	}
	return nil
}

func (v *TemporaryConfig) CheckGrant(item map[string]any) error {
	name, _ := item["name"].(string)
	for _, g := range v.Tools {
		if g.Name == name && g.matches(item) {
			return nil
		}
	}
	return ErrToolGrantChanged
}

func (g TemporaryGrant) matches(item map[string]any) bool {
	id, _ := item["credential_id"].(string)
	install, _ := item["plugin_installation"].(string)
	return g.Credential == id && g.Installation == install && item["connection_id"] == nil && g.Connection == ""
}
