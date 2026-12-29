package domain

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"
)

// AgentAsset references an immutable snapshot attachment. The Agent runtime
// requests content by name, never by a file ID supplied by the model.
type AgentAsset struct {
	WorkspaceSkillID string  `json:"-"`
	DisplayName      string  `json:"-"`
	Name             string  `json:"name"`
	Description      string  `json:"description"`
	Kind             string  `json:"file_kind"`
	ID               string  `json:"file_id"`
	Missing          bool    `json:"is_missing"`
	Size             *int64  `json:"size"`
	Hash             *string `json:"hash"`
	Media            *string `json:"mime_type"`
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

type SkillSelection struct {
	Tenant, Agent, Snapshot string
	Draft                   bool
}

type WorkspaceSkills interface {
	RuntimeSkills(context.Context, SkillSelection) ([]AgentAsset, error)
}

// LoadSkills appends unseen workspace releases after attached config assets.
// A missing local file is excluded from the runtime but remains a placeholder
// in the editable manifest. Internal archive identifiers stay off the wire.
func (s *AgentSoul) LoadSkills(ctx context.Context, reader WorkspaceSkills, selection SkillSelection, manifest bool) error {
	if reader == nil {
		return nil
	}
	extra, err := reader.RuntimeSkills(ctx, selection)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, f := range s.Skills {
		if !f.Missing || manifest {
			seen[f.Name] = true
		}
	}
	for _, skill := range extra {
		if !seen[skill.Name] {
			seen[skill.Name] = true
			s.Skills = append(s.Skills, skill)
		}
	}
	return nil
}
