package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) NotionBindings(ctx context.Context, tenant string) ([]domain.NotionBinding, error) {
	rows, err := sqlc.New(s.Pool).NotionBindings(ctx, tenant)
	if err != nil {
		return nil, err
	}
	out := make([]domain.NotionBinding, len(rows))
	for i, v := range rows {
		out[i] = domain.NotionBinding{ID: v.ID, Created: v.CreatedAt.Time.Unix(), Workspace: jsonObject(v.SourceInfo)}
	}
	return out, nil
}

// The pre-plugin table identifies a binding by its exact legacy token.
// Serialize upserts per workspace since it has no corresponding unique key.
func (s *Store) BindNotion(ctx context.Context, a domain.Scope, b domain.NotionBinding) error {
	if a.Service() || a.Dataset != "" || b.Token == "" || b.Workspace == nil {
		return domain.ErrForbidden
	}
	info, err := json.Marshal(b.Workspace)
	if err != nil {
		return err
	}
	return s.change(ctx, a, true, func(q *sqlc.Queries) error {
		return q.BindNotionAccount(ctx, sqlc.BindNotionAccountParams{ID: uuid.NewString(), Tenant: a.Tenant, Token: b.Token, Info: info})
	})
}

func (s *Store) ReadNotionBinding(ctx context.Context, tenant, id string) (domain.NotionBinding, error) {
	if uuid.Validate(id) != nil {
		return domain.NotionBinding{}, domain.ErrBindingMissing
	}
	row, err := sqlc.New(s.Pool).ReadNotionBinding(ctx, sqlc.ReadNotionBindingParams{Tenant: tenant, ID: id})
	if err != nil {
		return domain.NotionBinding{}, missing(err, domain.ErrBindingMissing)
	}
	return domain.NotionBinding{ID: id, Token: row.AccessToken, Workspace: jsonObject(row.SourceInfo)}, nil
}

func (s *Store) SyncNotionBinding(ctx context.Context, tenant string, old domain.NotionBinding, updated domain.Object) error {
	before, err := json.Marshal(old.Workspace)
	if err != nil {
		return err
	}
	after, err := json.Marshal(updated)
	if err != nil {
		return err
	}
	n, err := sqlc.New(s.Pool).UpdateNotionBinding(ctx, sqlc.UpdateNotionBindingParams{Tenant: tenant, ID: old.ID, Token: old.Token, Previous: before, Info: after})
	if err == nil && n != 1 {
		return domain.ErrBindingMissing
	}
	return err
}

func (s *Store) ToggleNotionBinding(ctx context.Context, tenant, id, action string) error {
	if uuid.Validate(id) != nil {
		return domain.ErrBindingMissing
	}
	if action != "enable" && action != "disable" {
		return domain.InvalidAction("Invalid action.")
	}
	q := sqlc.New(s.Pool)
	_, err := q.ToggleNotionBinding(ctx, sqlc.ToggleNotionBindingParams{Tenant: tenant, ID: id, Disable: action == "disable"})
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	exists, err := q.NotionBindingExists(ctx, sqlc.NotionBindingExistsParams{Tenant: tenant, ID: id})
	if err != nil {
		return err
	}
	if !exists {
		return domain.ErrBindingMissing
	}
	return domain.Invalid("Data source is already " + action + "d")
}
