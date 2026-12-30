package domain

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type AgentPackageFile struct{ Key, MIME, Extension string }
type PackageSkill struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	Priority    int    `json:"priority"`
	Key         string `json:"-"`
	Legacy      bool   `json:"-"`
}
type AgentExportSource struct {
	App  Metadata
	Site map[string]any
	AgentPackageSource
}

type AgentPackageSource struct {
	Metadata           AgentMetadata
	Soul               string
	Uploads, ToolFiles map[string]AgentPackageFile
	WorkspaceSkills    []PackageSkill
}

type AgentAsset struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Scope string `json:"scope,omitempty"`
	Name  string `json:"name,omitempty"`
	Key   string `json:"-"`
}

type AgentAssets struct {
	Skills  []AgentAsset
	Files   []AgentAsset
	Icons   []AgentAsset
	iconIDs map[string]string
}

type AgentPackage struct {
	Schema          int              `json:"schema_version"`
	Metadata        map[string]any   `json:"metadata"`
	Soul            map[string]any   `json:"soul"`
	Omitted         []map[string]any `json:"omitted_assets"`
	WorkspaceSkills []PackageSkill   `json:"workspace_skills"`
}

var packageExtension = regexp.MustCompile(`\.[a-z0-9]{1,16}$`)
var configSkillName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func assetExtension(name string) string {
	ext := packageExtension.FindString(strings.ToLower(name))
	if ext == "" || strings.Trim(name[:strings.LastIndexByte(name, '.')], ".") == "" {
		return ".bin"
	}
	return ext
}

func configName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\") && strings.IndexFunc(name, func(r rune) bool { return r < 32 }) < 0
}

func (a *AgentAssets) addSkill(name, key, scope string) string {
	id := fmt.Sprintf("s_%06d", len(a.Skills)+1)
	a.Skills = append(a.Skills, AgentAsset{ID: id, Path: id + ".zip", Key: key, Scope: scope, Name: name})
	return id
}

func (a *AgentAssets) CollectIcon(meta map[string]any, files map[string]AgentPackageFile) error {
	id := text(meta["icon"])
	if meta["icon_type"] != "image" || id == "" {
		return nil
	}
	if a.iconIDs == nil {
		a.iconIDs = map[string]string{}
	}
	if a.iconIDs[id] == "" {
		upload := files[id]
		if upload.Key == "" {
			return Invalid("App icon payload is unavailable")
		}
		ext := strings.ToLower(upload.Extension)
		switch ext {
		case "jpg", "jpeg", "png", "webp", "gif", "svg":
		default:
			return Invalid("App icon must be an image")
		}
		ref := fmt.Sprintf("i_%06d", len(a.Icons)+1)
		a.Icons = append(a.Icons, AgentAsset{ID: ref, Path: ref + "." + ext, Key: upload.Key})
		a.iconIDs[id] = ref
	}
	meta["icon"] = a.iconIDs[id]
	return nil
}

func (src AgentPackageSource) Portable(assets *AgentAssets) (AgentPackage, error) {
	var result AgentPackage
	soul, err := PortableAgentSoul(src.Soul)
	if err != nil {
		return result, err
	}
	m := src.Metadata
	if m.Name == "" || utf8.RuneCountInString(m.Name) > 255 {
		return result, ErrInvalid
	}
	meta := m.exportFields()
	meta["role"] = ""
	if m.Role != nil {
		meta["role"] = *m.Role
	}
	result = AgentPackage{Schema: 1, Metadata: meta, Soul: soul, Omitted: []map[string]any{}, WorkspaceSkills: []PackageSkill{}}
	for _, kind := range []string{"skill", "file"} {
		for _, raw := range entries(soul["config_"+kind+"s"]) {
			item := obj(raw)
			name, id := text(item["name"]), text(item["file_id"])
			missing := item["is_missing"] == true
			if !configName(name) || kind == "skill" && !configSkillName.MatchString(name) || missing && id != "" || !missing && strings.TrimSpace(id) == "" {
				return AgentPackage{}, ErrInvalid
			}
			if assets == nil || missing {
				result.Omitted = append(result.Omitted, map[string]any{"kind": kind, "name": name, "size": item["size"], "hash": item["hash"], "mime_type": item["mime_type"]})
				item["file_id"], item["is_missing"] = "", true
				continue
			}
			file := src.ToolFiles[id]
			if item["file_kind"] == "upload_file" {
				file = src.Uploads[id]
			}
			if file.Key == "" {
				return AgentPackage{}, Invalid(fmt.Sprintf("Config %s '%s' payload is unavailable", kind, name))
			}
			if kind == "skill" {
				item["file_id"] = assets.addSkill(name, file.Key, "agent_config")
				continue
			}
			ref := fmt.Sprintf("f_%06d", len(assets.Files)+1)
			assets.Files = append(assets.Files, AgentAsset{ID: ref, Path: ref + assetExtension(name), Key: file.Key})
			item["file_id"] = ref
			item["mime_type"] = cmp.Or(text(item["mime_type"]), file.MIME, "application/octet-stream")
		}
	}
	if assets == nil {
		result.WorkspaceSkills = append(result.WorkspaceSkills, src.WorkspaceSkills...)
	} else {
		if err = assets.CollectIcon(meta, src.Uploads); err != nil {
			return AgentPackage{}, err
		}
	}
	return result, nil
}

// Workspace skills are collected after all Agents' configured resources,
// so their IDs cannot collide with skills from a later Agent in the graph.
func (p *AgentPackage) CollectWorkspaceSkills(source []PackageSkill, assets *AgentAssets) error {
	skills := slices.Clone(source)
	slices.SortStableFunc(skills, func(a, b PackageSkill) int { return cmp.Compare(a.Priority, b.Priority) })
	seen := map[string]bool{}
	for _, item := range entries(p.Soul["config_skills"]) {
		if obj(item)["is_missing"] != true {
			seen[text(obj(item)["name"])] = true
		}
	}
	for _, s := range skills {
		if seen[s.Name] {
			continue
		}
		if s.Name == "" || utf8.RuneCountInString(s.Name) > 64 || s.Priority < 0 {
			return ErrInvalid
		}
		if s.Key == "" {
			return Invalid("Workspace Skill payload is unavailable")
		}
		assets.addSkill(s.Name, s.Key, "workspace")
		seen[s.Name] = true
		p.WorkspaceSkills = append(p.WorkspaceSkills, s)
	}
	return nil
}

func (m Metadata) exportFields() map[string]any {
	fields := map[string]any{"name": m.Name, "description": m.Description}
	for key, p := range map[string]*string{"icon_type": m.IconType, "icon": m.Icon, "icon_background": m.IconBackground} {
		if p == nil {
			fields[key] = nil
		} else {
			fields[key] = *p
		}
	}
	return fields
}

func (m Metadata) appHeader() map[string]any {
	app := m.exportFields()
	app["mode"], app["use_icon_as_answer_icon"] = m.Mode, m.AnswerIcon
	return app
}

func (src AgentExportSource) Document(assets *AgentAssets) (AgentDocument, error) {
	p, err := src.Portable(assets)
	if err != nil {
		return AgentDocument{}, err
	}
	app, site := src.App.appHeader(), maps.Clone(src.Site)
	if assets != nil {
		for _, metadata := range []map[string]any{app, site} {
			if err = assets.CollectIcon(metadata, src.Uploads); err != nil {
				return AgentDocument{}, err
			}
		}
		if err = p.CollectWorkspaceSkills(src.WorkspaceSkills, assets); err != nil {
			return AgentDocument{}, err
		}
	}
	const ref = "agent_1"
	return AgentDocument{Version: DSLVersion, Kind: "app", App: app, Site: site, Agent: AgentPackageReference{PackageRef: ref}, Packages: map[string]AgentPackage{ref: p}, Dependencies: []map[string]any{}}, nil
}
