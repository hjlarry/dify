package usecase

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type PackageSource interface {
	UpgradeSnapshots(context.Context, []string) ([]domain.UpgradeSnapshot, error)
	Latest(context.Context, []string) ([]domain.PluginVersion, error)
	ToolPackages(context.Context, []domain.MarketplacePlugin) ([]domain.ToolPackage, error)
	Search(ctx context.Context, query, category string, page, limit int) (domain.MarketplacePage, error)
	Download(context.Context, string, *domain.Release, int) ([]byte, error)
}

func (s *Service) PackageLimit() int {
	if limit := s.Auth.Config.PluginMaxPackageSize; limit > 0 {
		return limit
	}
	return 15 << 20
}

func (s *Service) UploadLimit(bundle bool) int {
	if !bundle {
		return s.PackageLimit()
	}
	if n := s.Auth.Config.PluginMaxBundleSize; n > 0 {
		return n
	}
	return 180 << 20
}

func (s *Service) ChangePermissions(ctx context.Context, sc domain.Scope, p domain.PluginPermissions) error {
	actor, ok := identity.Console(ctx)
	if !ok || sc.Account != actor.AccountID || sc.Tenant != actor.ID || (actor.Role != "owner" && actor.Role != "admin") {
		return domain.ErrForbidden
	}
	return s.Store.SavePermissions(ctx, sc.Tenant, p)
}

// CheckPlugin returns the local permission setting when it denies access.
// For task reads an empty scene means ordinary membership under RBAC.
func (s *Service) CheckPlugin(ctx context.Context, sc domain.Scope, permission string) (string, error) {
	actor, ok := identity.Console(ctx)
	if !ok || actor.AccountID != sc.Account || actor.ID != sc.Tenant {
		return "", domain.ErrForbidden
	}
	if s.Auth.Config.RBACEnabled {
		_, err := s.Authorize(ctx, permission)
		return "", err
	}
	p, err := s.Store.Permissions(ctx, sc.Tenant)
	if err != nil {
		return "", err
	}
	setting := p.Install
	if permission == "plugin_debug" {
		setting = p.Debug
	}
	if setting == "everyone" || setting == "admins" && (actor.Role == "admin" || actor.Role == "owner") {
		return "", nil
	}
	return setting, domain.ErrForbidden
}

func (s *Service) AllowLocalPackage(ctx context.Context, sc domain.Scope) error {
	if s.Auth.Config.Edition != "CLOUD" {
		return nil
	}
	plans, err := s.Auth.SaaS.Plans(ctx, []string{sc.Tenant})
	if err != nil {
		return err
	}
	if plan := plans[sc.Tenant]; plan != "professional" && plan != "team" {
		return identity.Reject(403, "paid_plan_required", "This feature requires a paid plan.")
	}
	return nil
}

func (s *Service) InstallationPolicy(ctx context.Context, source string) (domain.InstallationPolicy, error) {
	features, err := s.Auth.SystemFeatures(ctx)
	if err != nil {
		return domain.InstallationPolicy{}, err
	}
	rules, _ := features["plugin_installation_permission"].(domain.Object)
	scope, _ := rules["plugin_installation_scope"].(string)
	only, ok := rules["restrict_to_marketplace_only"].(bool)
	if !ok || scope == "none" || scope == "" || (only && source != "marketplace") || (source == "marketplace" && !s.Auth.Config.Marketplace) {
		return domain.InstallationPolicy{}, domain.ErrForbidden
	}
	return domain.InstallationPolicy{Scope: scope, MarketplaceOnly: only}, nil
}

func (s *Service) Upload(ctx context.Context, sc domain.Scope, body []byte, release *domain.Release, bundle bool) (any, error) {
	source := "package"
	if release != nil {
		source = "github"
	}
	policy, err := s.InstallationPolicy(ctx, source)
	if err != nil {
		return nil, err
	}
	if release != nil {
		if !release.Valid() {
			return nil, domain.ErrInvalid
		}
		body, err = s.Packages.Download(ctx, "", release, s.PackageLimit())
		if err != nil {
			return nil, err
		}
	}
	if len(body) == 0 || len(body) > s.UploadLimit(bundle) {
		return nil, domain.ErrInvalid
	}
	pkg, dependencies, err := s.Daemon.Upload(ctx, sc.Tenant, body, policy.MarketplaceOnly, bundle)
	if err != nil {
		return nil, err
	}
	if bundle {
		return dependencies, nil
	}
	if err := policy.Check(pkg, ""); err != nil {
		return nil, err
	}
	return pkg, nil
}

func (s *Service) resolvePackage(ctx context.Context, tenant, source, id string, policy domain.InstallationPolicy) (domain.Package, error) {
	var pkg domain.Package
	var err error
	if source == "marketplace" {
		if _, err = s.Daemon.Manifest(ctx, tenant, id); err != nil {
			var reason *domain.PluginError
			if !errors.As(err, &reason) || !reason.ClientSide() {
				return pkg, err
			}
			body, err := s.Packages.Download(ctx, id, nil, s.PackageLimit())
			if err != nil {
				if errors.Is(err, domain.ErrDaemon) {
					return pkg, errors.Join(domain.ErrMarketplace, err)
				}
				return pkg, err
			}
			pkg, _, err = s.Daemon.Upload(ctx, tenant, body, policy.MarketplaceOnly, false)
			if err != nil {
				return pkg, err
			}
			return pkg, policy.Check(pkg, id)
		}
	}
	// A package cached by another workspace can have a different trust level.
	pkg, err = s.Daemon.DecodePackage(ctx, tenant, id)
	if err != nil {
		return pkg, err
	}
	return pkg, policy.Check(pkg, id)
}

func (s *Service) MarketplaceManifest(ctx context.Context, sc domain.Scope, id string) (domain.Object, error) {
	policy, err := s.InstallationPolicy(ctx, "marketplace")
	if err != nil {
		return nil, err
	}
	pkg, err := s.resolvePackage(ctx, sc.Tenant, "marketplace", id, policy)
	return pkg.Manifest, err
}

type Install struct {
	domain.Release
	ID       string   `json:"plugin_unique_identifier"`
	IDs      []string `json:"plugin_unique_identifiers"`
	Original string   `json:"original_plugin_unique_identifier"`
	New      string   `json:"new_plugin_unique_identifier"`
}

func (s *Service) Install(ctx context.Context, sc domain.Scope, source string, upgrade bool, in Install) (domain.Object, error) {
	if source != "github" && source != "package" && source != "marketplace" {
		return nil, domain.ErrInvalid
	}
	policy, err := s.InstallationPolicy(ctx, source)
	if err != nil {
		return nil, err
	}
	if source == "github" {
		if !in.Release.Valid() {
			return nil, domain.ErrInvalid
		}
		in.IDs = []string{in.ID}
	}
	if upgrade {
		if !domain.ValidIdentifier(in.Original) || strings.SplitN(in.Original, ":", 2)[0] != strings.SplitN(in.New, ":", 2)[0] || in.Original == in.New {
			return nil, domain.ErrInvalid
		}
		in.IDs = []string{in.New}
	}
	if len(in.IDs) == 0 || len(in.IDs) > 256 {
		return nil, domain.ErrInvalid
	}
	seen := map[string]bool{}
	for _, id := range in.IDs {
		if !domain.ValidIdentifier(id) || seen[id] {
			return nil, domain.ErrInvalid
		}
		seen[id] = true
	}
	req := domain.InstallRequest{Source: source, IDs: in.IDs}
	for _, id := range in.IDs {
		if _, err := s.resolvePackage(ctx, sc.Tenant, source, id, policy); err != nil {
			return nil, err
		}
		meta := domain.Object{"plugin_unique_identifier": id}
		if source == "github" {
			meta = domain.Object{"repo": in.Repo, "version": in.Version, "package": in.File}
		}
		req.Metas = append(req.Metas, meta)
	}
	var result domain.Object
	if upgrade {
		s.retainPluginVersion(ctx, sc.Tenant, in.Original)
		result, err = s.Daemon.Upgrade(ctx, sc.Tenant, in.Original, req)
	} else {
		result, err = s.Daemon.Install(ctx, sc.Tenant, req)
	}
	if err == nil {
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		s.Store.InvalidatePluginCatalog(settle, sc.Tenant)
	}
	return result, err
}

// LatestVersions keeps the installed catalog usable if optional marketplace
// metadata is offline. Only successful batch responses populate the cache.
func (s *Service) LatestVersions(ctx context.Context, ids []string) map[string]*domain.PluginVersion {
	versions := s.Store.CachedPluginVersions(ctx, ids)
	missing := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, seen := versions[id]; !seen {
			versions[id] = nil
			missing = append(missing, id)
		}
	}
	if !s.Auth.Config.Marketplace || len(missing) == 0 {
		return versions
	}
	latest, err := s.Packages.Latest(ctx, missing)
	if err != nil {
		for _, id := range missing {
			delete(versions, id)
		}
		return versions
	}
	for i, v := range latest {
		versions[v.PluginID] = &latest[i]
	}
	s.Store.CachePluginVersions(ctx, latest)
	return versions
}

// Enterprise tracks runtimes even when the last workspace drops a version.
// This notification must finish before the daemon removes its reference.
// A manager outage does not change the daemon operation's outcome.
func (s *Service) retainPluginVersion(ctx context.Context, tenant, identifier string) {
	if s.Auth.Config.Edition == "ENTERPRISE" {
		if err := s.Auth.Enterprise.RetainPluginVersion(ctx, tenant, identifier); err != nil {
			slog.WarnContext(ctx, "enterprise plugin retention failed", "tenant_id", tenant)
		}
	}
}
