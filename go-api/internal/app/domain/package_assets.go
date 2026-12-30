package domain

import (
	"maps"
	"slices"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

type WorkflowAgentSource struct {
	Ref string
	AgentPackageSource
}

// AppPackageSource is a detached database snapshot. Storage reads can start
// once the read transaction has closed.
type AppPackageSource struct {
	Document Document
	Icons    map[string]AgentPackageFile
	Agents   []WorkflowAgentSource
}

type AppAssets struct {
	Agents map[string]AgentAssets
	Icons  []AgentAsset
}

// Collect assigns globally unique member names while preserving ownership
// by package. The reference exporter visits every configured file first,
// then App and Site icons, then workspace skills in node order.
func (src AppPackageSource) Collect() (Document, AppAssets, error) {
	doc := src.Document
	var pool AgentAssets
	assets := AppAssets{Agents: map[string]AgentAssets{}}
	if len(src.Agents) > 0 {
		doc.Agents = map[string]any{}
	}
	for _, s := range src.Agents {
		if s.Ref == "" || doc.Agents[s.Ref] != nil {
			return Document{}, AppAssets{}, ErrInvalid
		}
		skills, files := len(pool.Skills), len(pool.Files)
		pkg, err := s.Portable(&pool)
		if err != nil {
			return Document{}, AppAssets{}, err
		}
		doc.Agents[s.Ref] = pkg
		assets.Agents[s.Ref] = AgentAssets{Skills: slices.Clip(pool.Skills[skills:]), Files: slices.Clip(pool.Files[files:])}
	}
	app := doc.App.exportFields()
	if err := pool.CollectIcon(app, src.Icons); err != nil {
		return Document{}, AppAssets{}, err
	}
	if icon, ok := app["icon"].(string); ok {
		doc.App.Icon = &icon
	}
	if err := pool.CollectIcon(doc.Site, src.Icons); err != nil {
		return Document{}, AppAssets{}, err
	}
	assets.Icons = pool.Icons
	for _, s := range src.Agents {
		group := assets.Agents[s.Ref]
		pkg := doc.Agents[s.Ref].(AgentPackage)
		first := len(pool.Skills)
		if err := pkg.CollectWorkspaceSkills(s.WorkspaceSkills, &pool); err != nil {
			return Document{}, AppAssets{}, err
		}
		group.Skills = append(group.Skills, pool.Skills[first:]...)
		doc.Agents[s.Ref], assets.Agents[s.Ref] = pkg, group
	}
	return doc, assets, nil
}

func (a AppAssets) Validate(d Document) error {
	if d.Kind != "app" || validatePackageSite(d.Site) != nil {
		return ErrInvalid
	}
	switch d.App.Mode {
	case "workflow", "advanced-chat", "chat", "agent-chat":
	default:
		return ErrInvalid
	}
	icons := []map[string]any{d.App.exportFields(), d.Site}
	if len(a.Agents) > 0 {
		if d.Workflow == nil || d.App.Mode != "workflow" && d.App.Mode != "advanced-chat" || len(d.Agents) != len(a.Agents) {
			return ErrInvalid
		}
		used := map[string]bool{}
		for _, node := range d.Workflow.AgentNodes() {
			b := obj(node.Data["agent_binding"])
			if b["binding_type"] != "inline_agent" && b["binding_type"] != "roster_agent" {
				return ErrInvalid
			}
			ref := text(b["package_ref"])
			if _, ok := a.Agents[ref]; !ok || ref == "" {
				return ErrInvalid
			}
			if _, err := workflowJob(node.Data["agent_job"]); err != nil {
				return err
			}
			used[ref] = true
		}
		seen := map[string]bool{}
		for ref, group := range a.Agents {
			for _, resources := range [][]AgentAsset{group.Skills, group.Files} {
				for _, resource := range resources {
					if seen[resource.ID] {
						return ErrInvalid
					}
					seen[resource.ID] = true
				}
			}
			pkg, ok := d.Agents[ref].(AgentPackage)
			if !ok || !used[ref] || group.Validate(pkg) != nil {
				return ErrInvalid
			}
			icons = append(icons, pkg.Metadata)
		}
	}
	return (AgentAssets{Icons: a.Icons}).ValidateIcons(icons...)
}

func validatePackageSite(site map[string]any) error {
	for key, v := range site {
		if _, ok := siteFields[key]; !ok {
			return ErrInvalid
		}
		if v == nil {
			switch key {
			case "title", "default_language", "chat_color_theme_inverted", "custom_disclaimer", "show_workflow_steps", "use_icon_as_answer_icon":
				return ErrInvalid
			}
			continue
		}
		if key == "default_language" {
			lang, ok := identity.SupportedLanguage(text(v))
			if !ok {
				return ErrInvalid
			}
			site[key] = lang
		}
		if siteFields[key] == 0 {
			site[key] = coerceFormScalar(v, "boolean")
		}
	}
	return (&Document{Site: site}).validateSite()
}

// ReadPackages validates only the envelope and the fields needed to match
// bundled resources. The DSL importer handles model settings, plugins and
// version confirmation with the same diagnostics as plain YAML.
func (a AppAssets) ReadPackages(data map[string]any) (map[string]any, error) {
	app := obj(data["app"])
	if app == nil || data["site"] != nil && obj(data["site"]) == nil {
		return nil, ErrInvalid
	}
	kind, icon := text(app["icon_type"]), text(app["icon"])
	if kind == "image" && app["icon"] != nil {
		if _, ok := app["icon"].(string); !ok {
			return nil, ErrInvalid
		}
	}
	doc := Document{Kind: text(data["kind"]), App: Metadata{Mode: text(app["mode"]), IconType: &kind, Icon: &icon}, Site: obj(data["site"])}
	if len(a.Agents) > 0 {
		doc.Workflow = &WorkflowDocument{Graph: obj(obj(data["workflow"])["graph"])}
		doc.Agents = map[string]any{}
		for ref, raw := range obj(data["agent_packages"]) {
			pkg, err := ParseAgentPackage(obj(raw))
			if err != nil {
				return nil, err
			}
			doc.Agents[ref] = pkg
		}
	}
	if err := a.Validate(doc); err != nil {
		return nil, err
	}
	return doc.Agents, nil
}

// PlanAppFiles replaces only validated archive-local icon references before
// the ordinary application metadata and user overrides are checked. Planning
// allocates identities and performs no storage operations.
func (d *Document) PlanAppFiles(tenant string, assets AppAssets) error {
	icons, err := (AgentPackage{}).PlanAttachments(AgentAssets{Icons: assets.Icons})
	if err != nil {
		return err
	}
	ids := map[string]string{}
	for i := range icons {
		icons[i].Allocate(tenant)
		ids[icons[i].Asset.ID] = icons[i].ID
	}
	d.Files = icons
	if d.App.IconType != nil && *d.App.IconType == "image" && d.App.Icon != nil {
		if id := ids[*d.App.Icon]; id != "" {
			d.App.Icon = &id
		}
	}
	replace := func(meta map[string]any) {
		if id := ids[text(meta["icon"])]; id != "" && meta["icon_type"] == "image" {
			meta["icon"] = id
		}
	}
	replace(d.Site)
	for _, ref := range slices.Sorted(maps.Keys(assets.Agents)) {
		pkg, ok := d.Agents[ref].(AgentPackage)
		if !ok {
			return ErrInvalid
		}
		replace(pkg.Metadata)
		group, err := pkg.PlanAttachments(assets.Agents[ref])
		if err != nil {
			return err
		}
		for i := range group {
			group[i].Group = ref
		}
		d.Files = append(d.Files, group...)
	}
	return nil
}

func (d *Document) InstallAppFiles() ([]View, error) {
	groups := map[string][]PackageFile{}
	for _, file := range d.Files {
		if file.Group != "" {
			groups[file.Group] = append(groups[file.Group], file)
		}
	}
	var warnings []View
	for _, ref := range slices.Sorted(maps.Keys(d.Agents)) {
		pkg, ok := d.Agents[ref].(AgentPackage)
		if !ok {
			continue
		}
		issues, err := pkg.installAttachments(groups[ref])
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, issues...)
		d.Agents[ref] = pkg
	}
	return warnings, nil
}
