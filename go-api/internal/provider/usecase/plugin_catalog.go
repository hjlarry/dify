package usecase

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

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

// Console selects a concrete installation. OpenAPI selects a plugin by name.
// Only the daemon can supply the plugin name used for credential cleanup.
type Uninstall struct {
	InstallationID string `json:"plugin_installation_id"`
	Preserve       bool   `json:"preserve_credentials"`
	PluginID       string `json:"-"`
}

func (s *Service) Uninstall(ctx context.Context, sc domain.Scope, in Uninstall) (bool, error) {
	byName := in.PluginID != ""
	if byName && in.InstallationID != "" || !byName && uuid.Validate(in.InstallationID) != nil {
		return false, domain.ErrInvalid
	}
	catalog, err := s.PluginCatalog(ctx, sc.Tenant)
	if err != nil {
		return false, err
	}
	var found *InstalledPlugin
	for i, p := range catalog {
		if byName && p.Plugin == in.PluginID || !byName && p.InstallationID == in.InstallationID {
			found = &catalog[i]
			break
		}
	}
	if found == nil && byName {
		return false, domain.ErrMissing
	}
	// A repeated Console removal is idempotent. If the installation is
	// already gone we still ask the daemon but never infer a plugin ID.
	id := in.InstallationID
	if found != nil {
		if uuid.Validate(found.InstallationID) != nil || !domain.ValidPluginID(found.Plugin) {
			return false, domain.ErrProtocol
		}
		id = found.InstallationID
		s.retainPluginVersion(ctx, sc.Tenant, found.Identifier)
	}
	removed, err := s.Daemon.Uninstall(ctx, sc.Tenant, id)
	if err != nil || !removed {
		return false, err
	}
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	defer s.Store.InvalidatePluginCatalog(settle, sc.Tenant)
	if found != nil && !in.Preserve {
		if err := s.Store.RemovePluginCredentials(settle, sc.Tenant, found.Plugin); err != nil {
			return false, err
		}
	}
	return true, nil
}
