package usecase

import (
	"context"
	"errors"
	"io/fs"
	"slices"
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
	if errors.Is(err, provider.ErrMissing) || errors.Is(err, provider.ErrPluginIdentity) {
		return tool, connection.ErrConfiguration
	}
	if err != nil {
		return tool, connection.ErrCheckUnavailable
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
func (s *Service) PersonalGuest(sub identity.WebSubject, personal bool) (connection.Guest, error) {
	if sub.Mode != "workflow" && sub.Mode != "advanced-chat" {
		return connection.Guest{}, connection.ErrConfiguration
	}
	if sub.Linked || sub.User == "" || sub.Tenant == "" || sub.App == "" {
		return connection.Guest{}, connection.ErrIdentity
	}
	if personal && !s.Auth.Config.AnonymousEndUserAuth {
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

type personalTarget struct {
	workflow          string
	tool              provider.ToolProvider
	previous, current connection.Contract
	requirement       connection.Requirement
}

func (s *Service) compatibleContract(ctx context.Context, current, previous connection.Contract) bool {
	return current.Compatible(previous, func(artifact string) bool { return s.trustedPlugin(ctx, current.Tenant, artifact) })
}

// Provider management may continue after the authorization node is removed.
// Only compare the provider projection, including every originally approved
// OAuth client. A plugin-only revision can never approve a new OAuth client.
func (s *Service) requireProvider(ctx context.Context, previous connection.Contract, name, source string) (personalTarget, error) {
	var target personalTarget
	old, err := previous.Projection(name)
	if err != nil {
		return target, err
	}
	p := old.Providers[0]
	p.Clients = slices.Clone(p.Clients)
	if source != "" && !slices.ContainsFunc(p.Clients, func(c connection.Client) bool { return c.Source == source }) {
		p.Clients = append(p.Clients, connection.Client{Source: source})
	}
	tool, err := s.currentProvider(ctx, old.Tenant, &p)
	if err != nil {
		return target, err
	}
	current := connection.Contract{Tenant: old.Tenant, App: old.App, Providers: []connection.Provider{p}}
	if !s.compatibleContract(ctx, current, old) {
		id, err := s.saveContract(ctx, current)
		if err != nil {
			return target, err
		}
		return target, &connection.RevisionChange{Current: id}
	}
	return personalTarget{tool: tool, previous: old, current: current}, nil
}

func (s *Service) personalTarget(ctx context.Context, g connection.Guest, ref connection.Reference, kind string) (personalTarget, error) {
	var target personalTarget
	pub, previous, live, err := s.approvedGraph(ctx, g, "", "", ref.Revision)
	if err != nil {
		return target, err
	}
	for _, r := range live.Requirements {
		if !slices.Contains(r.Nodes, ref.Node) {
			continue
		}
		source := ""
		if kind == "oauth2" {
			source = r.OAuthSource()
		}
		if !slices.Contains(r.Methods, kind) {
			return target, connection.ErrConfiguration
		}
		target, err = s.requireProvider(ctx, previous, r.Provider, source)
		if err != nil {
			return target, err
		}
		if err := requireTool(target.tool, r); err != nil {
			return target, err
		}
		target.workflow, target.requirement = pub.Workflow, r
		return target, nil
	}
	return target, connection.ErrConfiguration
}

func (s *Service) PersonalKeySchema(ctx context.Context, g connection.Guest, ref connection.Reference) ([]provider.Object, error) {
	target, err := s.personalTarget(ctx, g, ref, "api-key")
	if err != nil {
		return nil, err
	}
	return connection.KeySchema(target.tool)
}

func requireTool(tool provider.ToolProvider, r connection.Requirement) error {
	if _, err := tool.Tool(r.Tool); err != nil {
		return connection.ErrConfiguration
	}
	for _, method := range r.Methods {
		if len(tool.Schema(method)) == 0 {
			return connection.ErrConfiguration
		}
	}
	if r.OAuthSource() == "workspace" && len(tool.Schema("client")) == 0 {
		return connection.ErrConfiguration
	}
	return nil
}

func (s *Service) approvedGraph(ctx context.Context, g connection.Guest, workflow, conversation, revision string) (domain.GuestPublication, connection.Contract, webContract, error) {
	var live webContract
	var old connection.Contract
	pub, err := s.Apps.GuestPublication(ctx, g, workflow, conversation)
	if err != nil {
		return pub, old, live, err
	}
	old, live, err = s.approvedContract(ctx, g, revision, pub.Graph)
	return pub, old, live, err
}

func (s *Service) approvedContract(ctx context.Context, g connection.Guest, revision string, graph domain.PublishedGraph) (connection.Contract, webContract, error) {
	var live webContract
	old, err := s.Apps.LoadConnectionRevision(ctx, g.Tenant, g.App, revision)
	if err != nil {
		return old, live, err
	}
	live, err = s.resolveContract(ctx, g.Tenant, g.App, &graph)
	if err != nil {
		return old, live, err
	}
	if live.revision != revision && !s.compatibleContract(ctx, live.Contract, old) {
		return old, live, &connection.RevisionChange{Current: live.revision}
	}
	return old, live, graph.ValidateConnections()
}
