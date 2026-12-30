package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

func (s Runs) RevisionChat(ctx context.Context, p domain.Principal) (generation.PriorRun, error) {
	if !p.Valid() || p.Role != "account" {
		return generation.PriorRun{}, domain.ErrNoWorkflow
	}
	row, err := sqlc.New(s.Pool).RevisionChat(ctx, sqlc.RevisionChatParams{Tenant: p.Tenant, App: p.App})
	if errors.Is(err, pgx.ErrNoRows) {
		return generation.PriorRun{}, nil
	}
	if err != nil {
		return generation.PriorRun{}, err
	}
	return generation.PriorRun{Data: []byte(row.Body), ErrorMessage: row.ErrorMessage}, nil
}

func (s Runs) RevisionNode(ctx context.Context, p domain.Principal, draft, node string) (sqlc.RevisionNodeRow, error) {
	if !p.Valid() || p.Role != "account" || uuid.Validate(draft) != nil || node == "" {
		return sqlc.RevisionNodeRow{}, domain.ErrNoWorkflow
	}
	row, err := sqlc.New(s.Pool).RevisionNode(ctx, sqlc.RevisionNodeParams{Tenant: p.Tenant, App: p.App, Workflow: draft, Node: node})
	return row, noRow(err, domain.ErrNoRun)
}
