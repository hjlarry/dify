package usecase

import (
	"context"
	"io/fs"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type webContract struct {
	connection.Contract
	plugins  map[string]provider.ToolProvider
	revision string
}

// Read the installed artifact on every validation, including after a remote
// credential check. A cached provider could authorize an intervening upgrade.
func (s *Service) currentProvider(ctx context.Context, tenant string, p *connection.Provider) (provider.ToolProvider, error) {
	id, err := provider.ToolID(p.Name)
	if err != nil || id.String() != p.Name || s.Personal == nil || s.Personal.Daemon == nil {
		return provider.ToolProvider{}, connection.ErrConfiguration
	}
	tool, err := s.Personal.Daemon.ToolProvider(ctx, tenant, id)
	if err != nil {
		return tool, err
	}
	if tool.ID != id || tool.Identifier == "" {
		return tool, connection.ErrConfiguration
	}
	p.Artifact = tool.Identifier
	if len(p.Clients) > 0 {
		clients, err := s.Personal.Store.ReadOAuthClient(ctx, provider.Scope{Tenant: tenant}, provider.OAuthProvider{ID: id})
		if err != nil {
			return tool, err
		}
		for i, c := range p.Clients {
			switch c.Source {
			case "platform":
				p.Clients[i] = connection.NewClient(c.Source, clients.SystemID, clients.System)
			case "workspace":
				clientID := ""
				if clients.Enabled {
					clientID = clients.ID
				}
				p.Clients[i] = connection.NewClient(c.Source, clientID, clients.Sealed)
			default:
				return tool, connection.ErrConfiguration
			}
		}
	}
	return tool, nil
}

func (s *Service) trustedPlugin(ctx context.Context, tenant, artifact string) bool {
	manifest, err := s.Personal.Daemon.Manifest(ctx, tenant, artifact)
	return err == nil && manifest["verified"] == true
}

func (s *Service) saveContract(ctx context.Context, c connection.Contract) (string, error) {
	snapshot, err := c.Canonical()
	if err != nil {
		return "", err
	}
	return s.Apps.ConnectionRevision(ctx, c.Tenant, c.App, snapshot)
}

func (s *Service) resolveContract(ctx context.Context, tenant, app string, graph *domain.PublishedGraph) (webContract, error) {
	var result webContract
	if graph == nil {
		return result, connection.ErrConfiguration
	}
	requirements, err := graph.ConnectionRequirements()
	if err != nil {
		return result, err
	}
	result.Contract = connection.ContractFor(tenant, app, requirements)
	result.plugins = map[string]provider.ToolProvider{}
	for i, p := range result.Providers {
		tool, err := s.currentProvider(ctx, tenant, &result.Providers[i])
		if err != nil {
			return result, err
		}
		result.plugins[p.Name] = tool
	}
	result.revision, err = s.saveContract(ctx, result.Contract)
	return result, err
}

func (s *Service) webRequirements(ctx context.Context, c webContract, language string) []domain.View {
	data := map[string]domain.View{}
	for _, p := range c.Providers {
		identity, _ := c.plugins[p.Name].Declaration["identity"].(map[string]any)
		labels, _ := identity["label"].(map[string]any)
		key := map[string]string{"zh-Hans": "zh_Hans", "pt-BR": "pt_BR", "ja-JP": "ja_JP"}[language]
		label, _ := labels[key].(string)
		if label == "" {
			label, _ = labels["en_US"].(string)
		}
		var dark any
		if filename, _ := identity["icon_dark"].(string); filename != "" {
			dark = s.Personal.PluginIcon(c.Tenant, filename)
		}
		data[p.Name] = domain.View{"provider_label": label, "plugin_unique_identifier": p.Artifact, "verified": s.trustedPlugin(ctx, c.Tenant, p.Artifact), "icon": s.Personal.PluginIcon(c.Tenant, identity["icon"]), "icon_dark": dark}
	}
	out := make([]domain.View, 0, len(c.Requirements))
	for _, r := range c.Requirements {
		row := domain.View{"node_id": r.Node, "node_ids": r.Nodes, "title": r.Title, "provider": r.Provider, "purpose": r.Purpose, "allowed_credential_types": r.Methods}
		for k, v := range data[r.Provider] {
			row[k] = v
		}
		out = append(out, row)
	}
	return out
}

// Only docs referenced by the published graph may be fetched with a Web passport.
func (s *Service) requireWebPlugin(ctx context.Context, sub identity.WebSubject, identifier string) error {
	d, err := s.Apps.SharedDefinition(ctx, sub.WebApp)
	if err != nil {
		return err
	}
	c, err := s.resolveContract(ctx, sub.Tenant, sub.App, d.Graph)
	if err == nil {
		for _, p := range c.Providers {
			if p.Artifact == identifier {
				return nil
			}
		}
	}
	return identity.ErrAppBroken
}

func (s *Service) WebPluginReadme(ctx context.Context, sub identity.WebSubject, identifier, language string) (domain.View, error) {
	if err := s.requireWebPlugin(ctx, sub, identifier); err != nil {
		return nil, err
	}
	readme, err := s.Personal.Daemon.Readme(ctx, sub.Tenant, identifier, language)
	if err != nil {
		return nil, identity.ErrAppBroken
	}
	return domain.View{"readme": readme}, nil
}

func (s *Service) WebPluginAsset(ctx context.Context, sub identity.WebSubject, identifier, name string) ([]byte, error) {
	if err := s.requireWebPlugin(ctx, sub, identifier); err != nil {
		return nil, err
	}
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") || strings.IndexFunc(name, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return nil, identity.Reject(400, "bad_request", "Invalid plugin asset filename.")
	}
	b, err := s.Personal.Daemon.Asset(ctx, sub.Tenant, identifier, name)
	if err != nil {
		return nil, identity.ErrAppBroken
	}
	return b, nil
}

// PersonalGuest accepts only the browser identity already loaded by WebRequired.
func (s *Service) PersonalGuest(sub identity.WebSubject) (connection.Guest, error) {
	if sub.Mode != "workflow" && sub.Mode != "advanced-chat" {
		return connection.Guest{}, connection.ErrConfiguration
	}
	if sub.Linked || sub.User == "" || sub.Tenant == "" || sub.App == "" {
		return connection.Guest{}, connection.ErrIdentity
	}
	if !s.Auth.Config.AnonymousEndUserAuth {
		return connection.Guest{}, connection.ErrLogin
	}
	return connection.Guest{Tenant: sub.Tenant, App: sub.App, User: sub.User}, nil
}

func (s *Service) PersonalRevision(ctx context.Context, g connection.Guest, id string) (string, error) {
	row, err := s.Apps.PersonalConnection(ctx, g, id)
	if err != nil {
		return "", err
	}
	p := connection.Provider{Name: row.Info.Provider}
	if row.Source != "" {
		p.Clients = []connection.Client{{Source: row.Source}}
	}
	if _, err = s.currentProvider(ctx, g.Tenant, &p); err != nil {
		return "", err
	}
	return s.saveProvider(ctx, g, p)
}

func (s *Service) saveProvider(ctx context.Context, g connection.Guest, p connection.Provider) (string, error) {
	return s.saveContract(ctx, connection.Contract{Tenant: g.Tenant, App: g.App, Providers: []connection.Provider{p}})
}
