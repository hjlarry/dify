package usecase

import (
	"context"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// InstalledPlugin omits installation metadata and all credential schemas.
type InstalledPlugin struct {
	domain.Installation
	Category                    string
	Label                       domain.Object
	ModelProvider, ToolProvider string
}

func installedPlugin(raw domain.Object) (InstalledPlugin, error) {
	var p InstalledPlugin
	p.InstallationID, _ = raw["installation_id"].(string)
	p.Plugin, _ = raw["plugin_id"].(string)
	p.Identifier, _ = raw["plugin_unique_identifier"].(string)
	p.Source, _ = raw["source"].(string)
	p.Version, _ = raw["version"].(string)
	decl, _ := raw["declaration"].(domain.Object)
	p.Label, _ = decl["label"].(domain.Object)
	if decl == nil || p.Plugin == "" || p.Version == "" || p.Source == "" || !strings.HasPrefix(p.Identifier, p.Plugin+":") {
		return p, domain.ErrProtocol
	}
	// Match PluginDeclaration.validate_category, including mixed declarations.
	p.Category = "extension"
	for _, key := range []string{"tool", "model", "datasource", "agent_strategy", "trigger"} {
		if v, _ := decl[key].(domain.Object); len(v) != 0 {
			p.Category = strings.ReplaceAll(key, "_", "-")
			break
		}
	}
	model, _ := decl["model"].(domain.Object)
	tool, _ := decl["tool"].(domain.Object)
	identity, _ := tool["identity"].(domain.Object)
	if name, _ := model["provider"].(string); name != "" {
		p.ModelProvider = p.Plugin + "/" + name
	}
	if name, _ := identity["name"].(string); name != "" {
		p.ToolProvider = p.Plugin + "/" + name
	}
	return p, nil
}

func (s *Service) PluginCatalog(ctx context.Context, tenant string) ([]InstalledPlugin, error) {
	// PluginInstaller.list_plugins requests the first 256 installations.
	page, err := s.Daemon.Plugins(ctx, tenant, domain.PluginList{Page: 1, Size: 256})
	if err != nil {
		return nil, err
	}
	out := make([]InstalledPlugin, 0, len(page.List))
	for _, raw := range page.List {
		p, err := installedPlugin(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
