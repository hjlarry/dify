package usecase

import (
	"context"
	"errors"
	"io"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

type Source struct {
	domain.ImportOptions
	Mode        string      `json:"mode"`
	YAML        string      `json:"yaml_content"`
	URL         string      `json:"yaml_url"`
	PackageURL  string      `json:"package_url"`
	TemplateID  string      `json:"template_id"`
	VersionID   string      `json:"version_id"`
	Package     io.ReaderAt `json:"-"`
	PackageSize int64       `json:"-"`
}

func (s *Service) Export(ctx context.Context, scope domain.Scope, version string, secret bool) (string, []byte, error) {
	doc, err := s.Apps.Export(ctx, scope, version, secret)
	if err != nil {
		return "", nil, err
	}
	return s.encodeExport(ctx, scope, doc, secret)
}

// ExportForEdit returns a precondition for the current draft even when the
// caller exports an old version. Read the draft first so a concurrent edit
// invalidates this precondition instead of silently becoming the new base.
func (s *Service) ExportForEdit(ctx context.Context, scope domain.Scope, version string, secret bool) ([]byte, *string, error) {
	draft, err := s.Apps.Export(ctx, scope, "", version == "" && secret)
	if err != nil && (version == "" || !errors.Is(err, domain.ErrNoDraft)) {
		return nil, nil, err
	}
	var token *string
	if draft.Workflow != nil {
		hash, err := draft.Workflow.DraftHash()
		if err != nil {
			return nil, nil, err
		}
		token = &hash
	}
	if version != "" && (draft.Workflow != nil || errors.Is(err, domain.ErrNoDraft)) {
		draft, err = s.Apps.Export(ctx, scope, version, secret)
		if err != nil {
			return nil, nil, err
		}
	}
	_, data, err := s.encodeExport(ctx, scope, draft, secret)
	return data, token, err
}

func (s *Service) encodeExport(ctx context.Context, scope domain.Scope, doc domain.Document, secret bool) (string, []byte, error) {
	if err := s.prepareExport(ctx, scope, &doc, secret); err != nil {
		return "", nil, err
	}
	data, err := dsl.Encode(doc)
	if err != nil {
		return "", nil, domain.Invalid("Failed to serialize app DSL.")
	}
	return doc.App.Name, data, nil
}

func (s *Service) prepareExport(ctx context.Context, scope domain.Scope, doc *domain.Document, secret bool) error {
	var err error
	if ids := doc.PluginIDs(); len(ids) != 0 {
		doc.Dependencies, err = s.Plugins.InstalledPlugins(ctx, scope.Tenant, ids)
		if err != nil {
			return err
		}
	}
	doc.Portable(scope.Tenant, secret, s.Auth.Config.EncryptDatasetIDs)
	return nil
}

func (s *Service) Confirm(ctx context.Context, scope domain.Scope, id string) (domain.ImportResult, error) {
	result := domain.NewImport(id)
	if uuid.Validate(id) != nil {
		return result.Failed("Import information expired or does not exist"), nil
	}
	pending, err := s.Apps.Take(ctx, id, scope)
	if err != nil {
		return importFailure(result, err)
	}
	return s.apply(ctx, scope, pending, result, true, nil)
}

func importFailure(r domain.ImportResult, err error) (domain.ImportResult, error) {
	var rejection *identity.Rejection
	if errors.As(err, &rejection) && rejection.Status != 403 && !errors.Is(err, domain.ErrImportStale) {
		return r.Failed(rejection.Message), nil
	}
	return r, err
}

func (s *Service) apply(ctx context.Context, scope domain.Scope, pending domain.PendingImport, result domain.ImportResult, confirmed bool, archive *dsl.AppArchive) (domain.ImportResult, error) {
	opts := pending.ImportOptions
	var doc domain.Document
	if err := dsl.Decode([]byte(pending.Content), &doc); err != nil {
		return result.Failed(err.Error()), nil
	}
	if err := result.CheckVersion(doc.Version, confirmed); err != nil {
		return importFailure(result, err)
	}
	doc.PreserveRoster = pending.CopySource != "" && opts.Target == ""
	if len(pending.ToolTargets) > 0 {
		doc.RetargetWorkflowTools(pending.ToolTargets)
	}
	if doc.App.Mode == "" {
		return result.Failed("Missing app mode"), nil
	}
	result.Warnings = append(result.Warnings, pending.Warnings...)
	if archive != nil {
		if len(archive.Agents) > 0 {
			doc.Agents = archive.Agents
		}
		doc.Site = archive.Site
		if err := doc.PlanAppFiles(scope.Tenant, archive.Assets); err != nil {
			return result, errInvalidAgentPackage
		}
	}
	var agent *domain.AgentImport
	if doc.App.Mode == "agent" {
		in, err := doc.PrepareAgent(opts)
		if err != nil {
			return importFailure(result, err)
		}
		agent = &in
		doc.Site = in.Site
	} else if err := doc.Prepare(opts, scope.Tenant); err != nil {
		return importFailure(result, err)
	}
	if err := domain.ValidateDependencies(doc.Dependencies); err != nil {
		return importFailure(result, err)
	}
	scope.App = opts.Target
	created := scope.App == ""
	if created {
		if err := s.CheckCreation(ctx, scope.Tenant); err != nil {
			return result, err
		}
	} else {
		if _, err := s.Authorize(ctx, scope.App, "app_import_export_dsl", false); err != nil {
			return result, err
		}
		app, err := s.Detail(ctx, scope)
		if err != nil {
			return importFailure(result, err)
		}
		target, _ := app["mode"].(string)
		if err = doc.Workflow.Overwrite(target); err != nil {
			return importFailure(result, err)
		}
	}
	if result.Status != "pending" {
		if err := s.filterImportSite(ctx, scope.Tenant, doc.Site); err != nil {
			return result, err
		}
	}
	var persisted bool
	if archive != nil {
		defer func() {
			if !persisted {
				s.Apps.DiscardPackageFiles(ctx, scope, doc.Files)
			}
		}()
		warnings, err := s.stageAppFiles(ctx, scope, &doc, archive)
		if err != nil {
			return result, err
		}
		result.Warnings = append(result.Warnings, warnings...)
	}
	if result.Status == "pending" {
		if archive != nil {
			data, err := dsl.Encode(doc)
			if err != nil {
				return result, errInvalidAgentPackage
			}
			pending.Content, pending.Files, pending.Warnings = string(data), doc.Files, result.Warnings
		}
		if !created {
			result.AppID = &scope.App
		}
		pending.Account, pending.Tenant, pending.Mode = scope.Account, scope.Tenant, "yaml-content"
		err := s.Apps.Remember(ctx, result.ID, pending)
		persisted = err == nil
		return result, err
	}
	if result.LegacyDependencies && len(doc.Dependencies) == 0 && s.Auth.Config.Marketplace {
		if ids := doc.PluginIDs(); len(ids) != 0 {
			deps, err := s.Plugins.LatestPlugins(ctx, ids)
			if err != nil {
				return result, err
			}
			doc.Dependencies = deps
		}
	}
	if agent != nil {
		if created && s.Auth.Config.RBACEnabled {
			if err := s.AgentAccess(ctx, scope, "agent_import_export_dsl", true); err != nil {
				if errors.Is(err, domain.ErrForbidden) {
					return result, identity.Reject(403, "forbidden", "Agent DSL import permission is required to import an Agent App")
				}
				return result, err
			}
		}
		return s.importAgent(ctx, scope, *agent, doc.Dependencies, result)
	}
	if created {
		doc.App.ImportID = pending.CreateID
	}
	doc.App.HoldAccess = created && s.Auth.Config.Edition == "ENTERPRISE"
	if err := s.PrepareExternalImport(ctx, scope, doc.Workflow); err != nil {
		return importFailure(result, err)
	}
	id, mode, warnings, err := s.Apps.Import(ctx, scope, doc, pending.DraftHash)
	if err != nil {
		return importFailure(result, err)
	}
	persisted = true
	scope.App = id
	result.Warnings = append(result.Warnings, warnings...)
	if len(result.Warnings) > 0 {
		result.Status = "completed-with-warnings"
	}
	result.AppID, result.Mode = &id, &mode
	if doc.App.HoldAccess {
		if err = s.initializeWebAccess(ctx, scope, mode, pending.CopySource, true, true); err != nil {
			return result, err
		}
	}
	if created && s.Auth.Config.RBACEnabled {
		s.bindAppCreator(ctx, scope, id)
	}
	return s.completeImport(ctx, scope, doc.Dependencies, result, created)
}

func (s *Service) filterImportSite(ctx context.Context, tenant string, site map[string]any) error {
	if len(site) > 0 && s.Auth.Config.BillingEnabled {
		sub, err := s.Auth.SaaS.Subscription(ctx, tenant, false)
		if err != nil {
			return err
		}
		if sub.Plan != "team" && sub.Plan != "professional" {
			delete(site, "copyright")
			delete(site, "input_placeholder")
		}
	}
	return nil
}

func (s *Service) completeImport(ctx context.Context, scope domain.Scope, deps []map[string]any, result domain.ImportResult, includePermissions bool) (domain.ImportResult, error) {
	id := scope.App
	if err := s.Apps.SaveDependencies(ctx, scope, deps); err != nil {
		// The database commit is durable. Report a warning rather than telling
		// clients to retry a creation that already succeeded.
		result.Status = "completed-with-warnings"
		result.Warnings = append(result.Warnings, domain.View{"code": "dependencies_unavailable", "path": "dependencies", "message": "The app was saved but its plugin dependencies could not be cached.", "details": domain.View{}})
	}
	if !includePermissions || !s.Auth.Config.RBACEnabled {
		return result, nil
	}
	user, _ := identity.Console(ctx)
	perms, err := s.Auth.Permissions(ctx, user, commercial.Resources{App: id})
	if err != nil {
		return result, err
	}
	result.Keys = append(result.Keys, perms.App.For(id)...)
	return result, nil
}

func (s *Service) MissingDependencies(ctx context.Context, scope domain.Scope) ([]map[string]any, error) {
	mode, err := s.Apps.ConsoleMode(ctx, scope)
	if err != nil {
		return nil, err
	}
	if mode == "agent" {
		scope.Agent, err = s.Apps.RosterAgentForApp(ctx, scope)
		if err != nil {
			return nil, err
		}
		if err = s.AgentAccess(ctx, scope, "agent_preview", false); err != nil {
			return nil, err
		}
	} else if _, err = s.Detail(ctx, scope); err != nil {
		return nil, err
	}
	return s.CheckedDependencies(ctx, scope)
}

// CheckedDependencies reads the cache only for a scope already authorized
// by the console above or by the OpenAPI authoring policy (OpenSettingScope).
func (s *Service) CheckedDependencies(ctx context.Context, scope domain.Scope) ([]map[string]any, error) {
	list, err := s.Apps.Dependencies(ctx, scope)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return []map[string]any{}, nil
	}
	return s.Plugins.MissingPlugins(ctx, scope.Tenant, list)
}

func (s *Service) CopyApp(ctx context.Context, sc domain.Scope, options domain.ImportOptions) (domain.ImportResult, error) {
	source, err := s.Apps.CopyDocument(ctx, sc)
	if err != nil {
		return domain.ImportResult{}, err
	}
	_, raw, err := s.encodeExport(ctx, sc, source, true)
	if err != nil {
		return domain.ImportResult{}, err
	}
	options.Target, options.ListMode = "", ""
	pending := domain.PendingImport{ImportOptions: options, Content: string(raw), CopySource: sc.App}
	sc.App = ""
	return s.apply(ctx, sc, pending, domain.NewImport(""), false, nil)
}

func (s *Service) importAgent(ctx context.Context, sc domain.Scope, in domain.AgentImport, deps []map[string]any, result domain.ImportResult) (domain.ImportResult, error) {
	created, warnings, err := s.Apps.ImportAgent(ctx, sc, in)
	if err != nil {
		if in.Archive {
			if errors.Is(err, domain.ErrIcon) || errors.Is(err, domain.ErrInvalid) {
				return result, errInvalidAgentPackage
			}
			return result, errAgentPackageImport
		}
		return importFailure(result, err)
	}
	mode := "agent"
	result.Mode, result.AppID = &mode, &created.App
	result.Warnings = append(result.Warnings, warnings...)
	if err = s.agentCreated(ctx, created); err != nil {
		result.Warnings = append(result.Warnings, domain.View{"code": "billing_cache_unavailable", "path": "agent", "message": "The Agent was saved but the subscription cache could not be refreshed.", "details": domain.View{}})
	}
	if len(result.Warnings) > 0 {
		result.Status = "completed-with-warnings"
	}
	return s.completeImport(ctx, created, deps, result, !in.Archive)
}
