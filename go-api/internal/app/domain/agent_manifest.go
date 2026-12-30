package domain

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

type AgentDocument struct {
	Version      string                  `json:"version"`
	Kind         string                  `json:"kind"`
	App          map[string]any          `json:"app"`
	Site         map[string]any          `json:"site,omitempty"`
	Agent        AgentPackageReference   `json:"agent"`
	Packages     map[string]AgentPackage `json:"agent_packages"`
	Dependencies []map[string]any        `json:"dependencies"`
}

type AgentPackageReference struct {
	PackageRef string `json:"package_ref"`
}

func (d AgentDocument) Package() (AgentPackage, error) {
	p, ok := d.Packages[d.Agent.PackageRef]
	if d.Version == "" || d.Kind != "app" || d.App["mode"] != "agent" || text(d.App["name"]) == "" || len(d.Packages) != 1 || d.Agent.PackageRef == "" || !ok || p.Schema != 1 || text(p.Metadata["name"]) == "" || p.Soul == nil {
		return AgentPackage{}, ErrInvalid
	}
	return p, nil
}

var packageID = regexp.MustCompile(`^[ifs]_[0-9]{6}$`)

// Validate the resource index before opening storage or materializing files.
// A member must belong to an Agent. Names and IDs are unique within a group.
func (a AgentAssets) Validate(packages ...AgentPackage) error {
	skills, files, workspace := map[string]string{}, map[string]bool{}, map[string]bool{}
	for _, item := range a.Skills {
		if !packageID.MatchString(item.ID) || item.ID[0] != 's' || item.Path != item.ID+".zip" || item.Name == "" || utf8.RuneCountInString(item.Name) > 64 {
			return ErrInvalid
		}
		if _, ok := skills[item.ID]; ok {
			return ErrInvalid
		}
		if _, ok := workspace[item.Name]; ok {
			return ErrInvalid
		}
		if item.Scope != "workspace" && item.Scope != "agent_config" {
			return ErrInvalid
		}
		skills[item.ID] = item.Name
		workspace[item.Name] = item.Scope == "workspace"
	}
	for _, item := range a.Files {
		if !packageID.MatchString(item.ID) || item.ID[0] != 'f' || files[item.ID] || !strings.HasPrefix(item.Path, item.ID+".") || strings.ContainsAny(item.Path, "/\\") || len(item.Path) > 255 {
			return ErrInvalid
		}
		files[item.ID] = true
	}
	used := map[string]bool{}
	names := map[string]bool{}
	for _, p := range packages {
		if p.Schema != 1 || p.Soul == nil {
			return ErrInvalid
		}
		switch p.Soul["schema_version"] {
		case 1, float64(1):
		default:
			return ErrInvalid
		}
		refs := map[string]bool{}
		for _, field := range []string{"config_skills", "config_files"} {
			for _, raw := range entries(p.Soul[field]) {
				item := obj(raw)
				id := text(item["file_id"])
				if item["is_missing"] == true {
					if id != "" {
						return ErrInvalid
					}
					continue
				}
				if refs[id] || id == "" {
					return ErrInvalid
				}
				if field == "config_skills" {
					name, ok := skills[id]
					if !ok || workspace[name] || name != text(item["name"]) {
						return ErrInvalid
					}
				} else if !files[id] {
					return ErrInvalid
				}
				refs[id], used[id] = true, true
			}
		}
		seen := map[string]bool{}
		for _, s := range p.WorkspaceSkills {
			if seen[s.Name] || !workspace[s.Name] || s.Priority < 0 {
				return ErrInvalid
			}
			seen[s.Name], names[s.Name] = true, true
		}
	}
	for id, name := range skills {
		if workspace[name] && !names[name] || !workspace[name] && !used[id] {
			return ErrInvalid
		}
	}
	for id := range files {
		if !used[id] {
			return ErrInvalid
		}
	}
	return nil
}

func (a AgentAssets) ValidateIcons(metadata ...map[string]any) error {
	refs := map[string]bool{}
	for _, m := range metadata {
		if m["icon_type"] != "image" || m["icon"] == nil {
			continue
		}
		id, ok := m["icon"].(string)
		if !ok {
			return ErrInvalid
		}
		if strings.HasPrefix(id, "i_") {
			refs[id] = true
		}
	}
	for _, icon := range a.Icons {
		if !packageID.MatchString(icon.ID) || icon.ID[0] != 'i' || !refs[icon.ID] {
			return ErrInvalid
		}
		if !strings.HasPrefix(icon.Path, icon.ID+".") {
			return ErrInvalid
		}
		extension := strings.TrimPrefix(icon.Path, icon.ID+".")
		if extension != strings.ToLower(extension) && extension != strings.ToUpper(extension) {
			return ErrInvalid
		}
		switch strings.ToLower(extension) {
		case "png", "jpg", "jpeg", "gif", "webp", "svg":
		default:
			return ErrInvalid
		}
		delete(refs, icon.ID)
	}
	if len(refs) != 0 {
		return ErrInvalid
	}
	return nil
}
