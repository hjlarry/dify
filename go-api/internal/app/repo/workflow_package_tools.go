package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) WorkflowPackageTools(ctx context.Context, tenant string, ids []string) ([]domain.ToolPackageSource, error) {
	requested := map[string]bool{}
	for _, id := range ids {
		requested[id] = true
	}
	valid := importIDs(requested)
	if len(valid) == 0 {
		return nil, nil
	}
	rows, err := sqlc.New(s.Pool).WorkflowPackageTools(ctx, sqlc.WorkflowPackageToolsParams{Tenant: tenant, Providers: valid})
	if err != nil {
		return nil, err
	}
	out := make([]domain.ToolPackageSource, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.ToolPackageSource{App: r.AppID, Workflow: r.WorkflowID, Maintainer: r.Maintainer, ProviderID: r.ProviderID, Name: r.Name, Label: r.Label, Icon: r.Icon, Description: r.Description, Parameters: r.ParameterConfiguration, Labels: r.Labels, Privacy: r.Privacy})
	}
	return out, nil
}

func (s *Store) ExistingWorkflowTools(ctx context.Context, tenant string) (map[string]string, error) {
	rows, err := sqlc.New(s.Pool).ExistingWorkflowTools(ctx, tenant)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Name
	}
	return out, nil
}
