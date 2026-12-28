package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// PinnedSources binds a trusted persisted invocation to the published
// versions it started with. Never consult a provider's current version here.
type PinnedSources struct {
	Pool     *pgxpool.Pool
	Bindings map[string]provider.WorkflowTool
}

func (s PinnedSources) Lookup(ctx context.Context, tenant, id string) (provider.WorkflowTool, error) {
	b, ok := s.Bindings[id]
	if !ok {
		return provider.WorkflowTool{}, provider.ErrMissing
	}
	if uuid.Validate(tenant) != nil || uuid.Validate(b.App) != nil || uuid.Validate(b.Workflow) != nil || b.Version == "" {
		return provider.WorkflowTool{}, domain.ErrPause
	}
	source, err := sqlc.New(s.Pool).PinnedWorkflowSource(ctx, sqlc.PinnedWorkflowSourceParams{Tenant: tenant, App: b.App, Workflow: b.Workflow, Version: b.Version})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && source.Kind != b.Kind {
		return provider.WorkflowTool{}, domain.ErrPause
	}
	if err != nil {
		return provider.WorkflowTool{}, err
	}
	b.Graph, b.Environment, b.Features = source.Graph, source.EnvironmentVariables, source.Features
	return b, nil
}
