package domain

import (
	"encoding/json"
	"strings"
)

// ExternalCallCard is the public allowlist shared by the editor and the
// runtime candidate list. The raw provider envelope may contain credentials,
// endpoint details and obsoleted fields unrelated to an Agent's abilities.
func ExternalCallCard(name, revision string, raw []byte) map[string]any {
	var card map[string]any
	if json.Unmarshal(raw, &card) != nil || card == nil {
		return nil
	}
	field := func(obj map[string]any, key string) string { value, _ := obj[key].(string); return value }
	list := func(value any) []string {
		arr, _ := value.([]any)
		out := []string{}
		seen := map[string]bool{}
		for _, item := range arr {
			s, ok := item.(string)
			if !ok {
				return []string{}
			}
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		return out
	}
	description := field(card, "description")
	if provider := strings.TrimSpace(field(card, "name")); provider != "" {
		if description != "" {
			description += "\n"
		}
		description += "Provider name: " + provider
	}
	var version any
	if v := field(card, "version"); v != "" {
		version = v
	}
	skills := []map[string]any{}
	items, _ := card["skills"].([]any)
	for _, item := range items {
		s, _ := item.(map[string]any)
		id, idOK := s["id"].(string)
		label, nameOK := s["name"].(string)
		if !nameOK || !idOK {
			continue
		}
		skills = append(skills, map[string]any{"id": id, "name": label, "description": field(s, "description"), "examples": list(s["examples"]), "input_modes": list(s["inputModes"]), "output_modes": list(s["outputModes"])})
	}
	return map[string]any{"name": name, "description": description, "version_id": revision, "version": version, "input_modes": list(card["defaultInputModes"]),
		"output_modes": list(card["defaultOutputModes"]), "skills": skills, "inputs": []any{}}
}

// ExternalCallEvent contains the persisted result of one transport observation.
// An uncertain provider action must retain its original dispatch and context.
type ExternalCallEvent struct {
	Terminal                *CallTerminal
	Unknown, State, Blocked string
	Posts                   []CallPost
}
