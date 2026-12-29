package usecase

import (
	"context"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type AgentDeclarations interface {
	AgentToolCandidates(context.Context, string) ([]provider.Object, error)
	AgentDeclarations(context.Context, provider.Scope, string, string) (provider.AgentCatalog, error)
}

func (s *Service) validateDatasets(ctx context.Context, sc domain.Scope, c domain.AgentComposer) error {
	if len(c.Datasets) == 0 {
		return nil
	}
	labels, err := s.Apps.ComposerDatasets(ctx, sc.Tenant, c.Datasets)
	if err != nil {
		return err
	}
	var missing []string
	for _, id := range c.Datasets {
		if labels[id] == nil {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return domain.ComposerError("knowledge_dataset_not_found: knowledge sets reference missing or out-of-scope datasets: " + strings.Join(missing, ", "))
	}
	return nil
}

func (s *Service) checkAgentTools(ctx context.Context, sc domain.Scope, c domain.AgentComposer) domain.ComposerValidation {
	return c.CheckTools(s.toolLookup(ctx, sc))
}

func (s *Service) toolLookup(ctx context.Context, sc domain.Scope) func(string, string) (provider.AgentCatalog, error) {
	return func(kind, id string) (provider.AgentCatalog, error) {
		if s.AgentTools == nil {
			return provider.AgentCatalog{}, provider.ErrProtocol
		}
		return s.AgentTools.AgentDeclarations(ctx, provider.Scope{Tenant: sc.Tenant, Account: sc.Account}, kind, id)
	}
}

func (s *Service) ValidateComposer(ctx context.Context, sc domain.Scope, input map[string]any) (domain.ComposerValidation, error) {
	var out domain.ComposerValidation
	c, err := domain.ParseAgentComposer(input, false)
	if err != nil {
		return out, err
	}
	if sc.Agent == "" {
		err = s.Apps.RequireComposerWorkflow(ctx, sc)
	} else {
		_, err = s.Apps.AgentComposer(ctx, sc)
	}
	if err != nil {
		return out, err
	}
	if err = c.ValidatePublish(); err != nil {
		return out, err
	}
	if err = s.Apps.CheckComposerApps(ctx, sc.Tenant, c.ToolApps); err != nil {
		return out, err
	}
	if err = s.validateDatasets(ctx, sc, c); err != nil {
		return out, err
	}
	return s.checkAgentTools(ctx, sc, c), nil
}

func (s *Service) ComposerCandidates(ctx context.Context, sc domain.Scope, node string) (domain.View, error) {
	source, err := s.Apps.ComposerChoices(ctx, sc, node)
	if err != nil {
		return nil, err
	}
	labels, err := s.Apps.ComposerDatasets(ctx, sc.Tenant, source.Composer.Datasets)
	if err != nil {
		return nil, err
	}
	var choices []provider.Object
	if s.AgentTools != nil {
		// The tool list is best effort, independent of locally stored candidates.
		choices, _ = s.AgentTools.AgentToolCandidates(ctx, sc.Tenant)
	}
	return source.Response(labels, choices), nil
}

func (s *Service) workflowToolChecks(ctx context.Context, sc domain.Scope) (map[string][]domain.AgentToolIssue, error) {
	sources, err := s.Apps.WorkflowAgentConfigurations(ctx, sc)
	if err != nil || len(sources) == 0 {
		return nil, err
	}
	type declaration struct {
		catalog provider.AgentCatalog
		err     error
	}
	cache := map[[2]string]declaration{}
	lookup := s.toolLookup(ctx, sc)
	checks := map[string][]domain.AgentToolIssue{}
	for version, c := range sources {
		if err = s.Apps.CheckComposerApps(ctx, sc.Tenant, c.ToolApps); err != nil {
			return nil, err
		}
		result := c.CheckTools(func(kind, id string) (provider.AgentCatalog, error) {
			key := [2]string{kind, id}
			entry, ok := cache[key]
			if !ok {
				entry.catalog, entry.err = lookup(kind, id)
				cache[key] = entry
			}
			return entry.catalog, entry.err
		})
		checks[version] = result.Issues
	}
	return checks, nil
}
