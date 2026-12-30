package domain

import (
	"encoding/json"
	"strings"
)

// PortableAgentSoul decodes a detached copy. The same credential policy
// applies to YAML, packaged Agents and Agents embedded in workflows.
func PortableAgentSoul(raw string) (map[string]any, error) {
	var soul map[string]any
	if json.Unmarshal([]byte(raw), &soul) != nil || soul == nil {
		return nil, ErrInvalid
	}
	draft := AgentComposer{Soul: soul}
	if err := draft.normalizeLegacy(); err != nil {
		return nil, err
	}
	schema := composerValidator().Properties["agent_soul"]
	if schema.Validate(soul) != nil {
		return nil, ErrInvalid
	}
	composerDefaults(schema, soul)
	if model := obj(soul["model"]); model != nil {
		model["credential_ref"] = nil
	}
	tools := obj(soul["tools"])
	for _, entry := range entries(tools["dify_tools"]) {
		tool := obj(entry)
		tool["credential_type"] = "unauthorized"
		tool["credential_ref"] = nil
		clearToolSecrets(tool["runtime_parameters"])
	}
	for _, entry := range entries(tools["cli_tools"]) {
		tool := obj(entry)
		if tool["env"] == nil {
			tool["env"] = map[string]any{}
		}
		clearSecretRefs(obj(tool["env"]))
	}
	clearSecretRefs(obj(soul["env"]))
	for _, entry := range entries(obj(soul["human"])["contacts"]) {
		contact := obj(entry)
		for _, key := range []string{"id", "contact_id", "human_id", "tenant_id"} {
			contact[key] = nil
		}
	}
	// Restore null fields from the validated secret reference type. No
	// source identifiers survive, even on flexible extension objects.
	if schema.Validate(soul) != nil {
		return nil, ErrInvalid
	}
	composerDefaults(schema, soul)
	// Agent packages use model_dump without aliases, unlike the editor API.
	for _, raw := range entries(obj(soul["knowledge"])["sets"]) {
		filter := obj(obj(raw)["metadata_filtering"])
		if model, ok := filter["model_config"]; ok {
			filter["metadata_model_config"] = model
			delete(filter, "model_config")
		}
	}
	return soul, nil
}

func clearSecretRefs(env map[string]any) {
	for _, entry := range entries(env["secret_refs"]) {
		ref := obj(entry)
		for key := range ref {
			switch key {
			case "name", "key", "env_name", "variable", "type", "provider":
			default:
				delete(ref, key)
			}
		}
	}
}

func clearToolSecrets(value any) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			clearToolSecrets(item)
		}
	case map[string]any:
		for key, item := range v {
			name := strings.ToLower(key)
			if strings.Contains(name, "credential") || strings.Contains(name, "secret") || strings.Contains(name, "password") || strings.HasSuffix(name, "file_id") || name == "api_key" || name == "token" || name == "access_token" || name == "refresh_token" {
				v[key] = nil
			} else {
				clearToolSecrets(item)
			}
		}
	}
}
