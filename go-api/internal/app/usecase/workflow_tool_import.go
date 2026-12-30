package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type WorkflowPublisher interface {
	PublishTool(context.Context, provider.Scope, provider.StoredProvider) (string, error)
}

func (s *Service) importWorkflowTools(ctx context.Context, sc domain.Scope, opts domain.ImportOptions, app *dsl.AppArchive, result domain.ImportResult) (domain.ImportResult, error) {
	var root domain.Document
	if err := dsl.Decode([]byte(app.DSL), &root); err != nil {
		return result.Failed(err.Error()), nil
	}
	if err := opts.ValidateTarget(root.App.Mode); err != nil {
		return importFailure(result, err)
	}
	if opts.Target != "" {
		if _, err := s.Authorize(ctx, opts.Target, "app_import_export_dsl", false); err != nil {
			return result, err
		}
	}
	existing, err := s.Apps.ExistingWorkflowTools(ctx, sc.Tenant)
	if err != nil {
		return result, err
	}
	targets := domain.PlanWorkflowTools(app.Tools, existing)
	missing := 0
	for _, target := range targets {
		if target.Create {
			missing++
		}
	}
	if missing > 0 {
		if _, err = s.Authorize(ctx, "", "tool_manage", true); err != nil {
			return result, err
		}
		if s.WorkflowTools == nil {
			return result, errors.New("workflow tool publisher unavailable")
		}
	}
	count := missing
	if opts.Target == "" {
		count++
	}
	if err = s.checkCreation(ctx, sc.Tenant, count); err != nil {
		return result, err
	}

	// A package can contain cycles. Allocate all provider IDs up front, then
	// publish the children in manifest order. Reused Apps never enter cleanup.
	var created []string
	var warnings []domain.View
	defer func() {
		if len(created) == 0 {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		for i := len(created) - 1; i >= 0; i-- {
			child := sc
			child.App = created[i]
			if err := s.Delete(cleanup, child); err != nil {
				slog.ErrorContext(cleanup, "remove workflow tool after failed package import", "app_id", child.App, "error", err)
			}
		}
	}()
	for i, tool := range app.Tools {
		target := targets[tool.ProviderID]
		if !target.Create {
			continue
		}
		nested, err := s.PackageLimits.OpenWorkflowTool(ctx, app, i)
		if err != nil {
			return result, errInvalidAgentPackage
		}
		imported, err := s.apply(ctx, sc, domain.PendingImport{ToolTargets: targets, Content: nested.DSL}, domain.NewImport(""), false, nested)
		closeErr := nested.Close()
		if imported.AppID != nil {
			created = append(created, *imported.AppID)
		}
		if err != nil {
			return result, err
		}
		if closeErr != nil {
			return result, closeErr
		}
		if imported.AppID == nil || imported.Status != "completed" && imported.Status != "completed-with-warnings" {
			return result, errInvalidAgentPackage
		}
		child := sc
		child.App = *imported.AppID
		if err = s.publishImportedTool(ctx, child, tool, target); err != nil {
			return result, err
		}
		for _, warning := range imported.Warnings {
			path, _ := warning["path"].(string)
			warning["path"] = "workflow_tools." + tool.ID + "." + path
			warnings = append(warnings, warning)
		}
	}
	result, err = s.apply(ctx, sc, domain.PendingImport{ImportOptions: opts, Content: app.DSL, ToolTargets: targets}, result, false, app)
	// A post-commit permission or control-plane error does not undo the root.
	// Its workflow now refers to the newly published providers.
	if result.AppID != nil && result.Status != "failed" {
		created = nil
		if len(warnings) > 0 {
			result.Warnings = append(warnings, result.Warnings...)
			if result.Status == "completed" {
				result.Status = "completed-with-warnings"
			}
		}
	}
	return result, err
}

func (s *Service) publishImportedTool(ctx context.Context, sc domain.Scope, tool domain.PackagedTool, target domain.ToolTarget) error {
	if _, err := s.Publish(ctx, sc, domain.Mark{}); err != nil {
		return toolImportError(err)
	}
	icon, err := json.Marshal(tool.Icon)
	if err != nil {
		return errInvalidAgentPackage
	}
	params, err := json.Marshal(tool.Parameters)
	if err != nil {
		return errInvalidAgentPackage
	}
	id, err := s.WorkflowTools.PublishTool(ctx, provider.Scope{Tenant: sc.Tenant, Account: sc.Account}, provider.StoredProvider{
		Name: target.Name, Label: tool.Label, Icon: string(icon), Description: tool.Description, Labels: tool.Labels,
		Workflow: provider.WorkflowTool{App: sc.App, ImportID: target.ProviderID, Parameters: string(params), Privacy: tool.Privacy},
	})
	if err != nil {
		return toolImportError(err)
	}
	if id != target.ProviderID {
		return errInvalidAgentPackage
	}
	return nil
}

func toolImportError(err error) error {
	var rejection *identity.Rejection
	if errors.Is(err, provider.ErrInvalid) || errors.As(err, &rejection) && rejection.Status == 400 {
		return errInvalidAgentPackage
	}
	return err
}
