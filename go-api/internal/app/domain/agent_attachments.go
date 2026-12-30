package domain

import (
	"cmp"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
)

// A PackageFile separates the archive-local reference from its new tenant ID.
// Broken Skills keep only the original archive size and digest for display.
type PackageFile struct {
	Group                               string
	Asset                               AgentAsset
	Kind, Name, MIME, Extension         string
	ID, Key, Hash, Description, Invalid string
	Size                                int64
}

func (f PackageFile) IsUpload() bool { return f.Kind == "upload_file" || f.Kind == "icon" }

func (f *PackageFile) Allocate(tenant string) {
	f.ID = uuid.NewString()
	f.Key = f.storageKey(tenant)
}

func (f PackageFile) OwnedBy(tenant string) bool {
	return uuid.Validate(f.ID) == nil && f.Key == f.storageKey(tenant)
}

func (f PackageFile) storageKey(tenant string) string {
	suffix := assetExtension(f.Name)
	if f.IsUpload() {
		return "upload_files/" + tenant + "/" + f.ID + suffix
	}
	return "tools/" + tenant + "/" + strings.ReplaceAll(f.ID, "-", "") + suffix
}

func (p AgentPackage) PlanAttachments(assets AgentAssets) ([]PackageFile, error) {
	var files []PackageFile
	for _, a := range assets.Icons {
		files = append(files, PackageFile{Asset: a, Kind: "icon", Name: a.Path, MIME: skill.GuessMime(a.Path), Extension: strings.TrimPrefix(strings.ToLower(path.Ext(a.Path)), ".")})
	}
	descriptions := map[string]string{}
	for _, s := range p.WorkspaceSkills {
		descriptions[s.Name] = s.Description
	}
	names := map[string]bool{}
	for _, raw := range entries(p.Soul["config_skills"]) {
		item := obj(raw)
		name := text(item["name"])
		if names[name] || !configSkillName.MatchString(name) {
			return nil, ErrInvalid
		}
		names[name] = true
		descriptions[name] = text(item["description"])
	}
	for _, a := range assets.Skills {
		if !configSkillName.MatchString(a.Name) || a.Scope == "workspace" && names[a.Name] {
			return nil, ErrInvalid
		}
		names[a.Name] = true
		files = append(files, PackageFile{Asset: a, Kind: "skill", Name: a.Name + ".zip", MIME: "application/zip", Extension: "zip", Description: descriptions[a.Name]})
	}
	clear(names)
	byID := map[string]map[string]any{}
	for _, raw := range entries(p.Soul["config_files"]) {
		item := obj(raw)
		name := text(item["name"])
		if names[name] || !configName(name) || utf8.RuneCountInString(name) > 255 {
			return nil, ErrInvalid
		}
		names[name] = true
		if item["is_missing"] != true {
			byID[text(item["file_id"])] = item
		}
	}
	for _, a := range assets.Files {
		item := byID[a.ID]
		name, kind := text(item["name"]), text(item["file_kind"])
		if item == nil || kind != "tool_file" && kind != "upload_file" {
			return nil, ErrInvalid
		}
		ext := path.Ext(name)
		if strings.Trim(strings.TrimSuffix(name, ext), ".") == "" {
			ext = ""
		}
		files = append(files, PackageFile{Asset: a, Kind: kind, Name: name, Extension: strings.TrimPrefix(strings.ToLower(ext), "."), MIME: cmp.Or(text(item["mime_type"]), "application/octet-stream")})
	}
	return files, nil
}

// InstallAttachments consumes a validated archive. Workspace skills become
// attached config files so a namesake in another workspace cannot take over.
func (d *AgentDocument) InstallAttachments(files []PackageFile) ([]View, error) {
	p, err := d.Package()
	if err != nil {
		return nil, err
	}
	warnings, err := p.installAttachments(files, d.App, d.Site, p.Metadata)
	if err == nil {
		d.Packages[d.Agent.PackageRef] = p
	}
	return warnings, err
}

func (p *AgentPackage) installAttachments(files []PackageFile, icons ...map[string]any) ([]View, error) {
	targets := map[string]map[string]any{}
	for _, field := range []string{"config_skills", "config_files"} {
		for _, raw := range entries(p.Soul[field]) {
			item := obj(raw)
			if item["is_missing"] != true {
				targets[text(item["file_id"])] = item
			}
		}
	}
	var warnings []View
	for _, f := range files {
		a := f.Asset
		if f.Invalid == "" && uuid.Validate(f.ID) != nil {
			return nil, ErrInvalid
		}
		if f.Kind == "icon" {
			for _, m := range icons {
				if m["icon_type"] == "image" && m["icon"] == a.ID {
					m["icon"] = f.ID
				}
			}
			continue
		}
		dest := targets[a.ID]
		if f.Kind == "skill" && a.Scope == "workspace" {
			dest = map[string]any{}
			p.Soul["config_skills"] = append(entries(p.Soul["config_skills"]), dest)
		}
		if dest == nil {
			return nil, ErrInvalid
		}
		if f.Kind == "skill" {
			dest["name"], dest["description"], dest["file_kind"] = a.Name, f.Description, "tool_file"
			if f.Invalid != "" {
				warnings = append(warnings, agentWarning("skill_missing", "skills."+a.ID, "Skill "+pyjson.Repr(a.Name)+" is damaged and must be uploaded again.", View{"name": a.Name, "reason": f.Invalid, "path": a.Path}))
			}
		}
		dest["file_id"], dest["is_missing"] = f.ID, f.Invalid != ""
		dest["size"], dest["mime_type"] = f.Size, f.MIME
		dest["hash"] = nil
		if f.Hash != "" {
			dest["hash"] = f.Hash
		}
	}
	p.Omitted = []map[string]any{}
	p.WorkspaceSkills = []PackageSkill{}
	return warnings, nil
}
