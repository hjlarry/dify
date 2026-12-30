package domain

import "slices"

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
	if d.Kind != "app" {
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
