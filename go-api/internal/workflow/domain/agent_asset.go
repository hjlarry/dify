package domain

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// AgentAsset references an immutable snapshot attachment. The Agent runtime
// requests content by name, never by a file ID supplied by the model.
type AgentAsset struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Kind        string  `json:"file_kind"`
	ID          string  `json:"file_id"`
	Missing     bool    `json:"is_missing"`
	Size        *int64  `json:"size"`
	Hash        *string `json:"hash"`
	Media       *string `json:"mime_type"`
}

var skillName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func ValidAssetName(name string, skill bool) bool {
	if name == "" || name == "." || name == ".." || utf8.RuneCountInString(name) > 255 || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, func(r rune) bool { return r < 32 }) >= 0 {
		return false
	}
	return !skill || skillName.MatchString(name)
}
func validateAgentAssets(assets []AgentAsset, skill bool) bool {
	seen := map[string]bool{}
	for i := range assets {
		a := &assets[i]
		a.Name = strings.TrimSpace(a.Name)
		if !ValidAssetName(a.Name, skill) || seen[a.Name] || a.Missing != (strings.TrimSpace(a.ID) == "") {
			return false
		}
		if skill {
			if a.Kind == "" {
				a.Kind = "tool_file"
			}
			if a.Media == nil {
				m := "application/zip"
				a.Media = &m
			}
		}
		if a.Kind != "tool_file" && (skill || a.Kind != "upload_file") {
			return false
		}
		seen[a.Name] = true
	}
	return true
}

func (a AgentAsset) Metadata(skill bool) map[string]any {
	m := map[string]any{"name": a.Name, "size": a.Size, "mime_type": a.Media}
	if skill {
		m["description"] = a.Description
	}
	return m
}

func (s AgentSoul) ConfigKeys() []string {
	keys := []string{}
	for _, item := range s.Env.Variables {
		for _, key := range []string{"key", "name", "env_name", "variable"} {
			if name, _ := item[key].(string); name != "" {
				keys = append(keys, name)
				break
			}
		}
	}
	return keys
}
