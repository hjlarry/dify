package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) HasWorkspaceManager(ctx context.Context, tenant string) (bool, error) {
	return sqlc.New(s.pool).HasWorkspaceManager(ctx, tenant)
}

func (s *Store) UpdateWorkspace(ctx context.Context, sc domain.ConsoleSubject, in domain.WorkspaceChanges) (domain.ConsoleSubject, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.LockWorkspaceConfig(ctx, sqlc.LockWorkspaceConfigParams{Tenant: sc.ID, Account: sc.AccountID})
		if err != nil {
			return notFound(err, domain.Reject(404, "not_found", "Workspace not found."))
		}
		sc.Role, sc.Name, sc.CustomConfig = row.Role, row.Name, row.CustomConfig
		if in.Name != nil {
			sc.Name = *in.Name
		} else {
			brand, err := sc.Brand()
			if err != nil {
				return err
			}
			if in.Remove != nil {
				brand.Remove = *in.Remove
			}
			if in.Logo != nil {
				logo := *in.Logo
				if logo != "" && (brand.Logo == nil || logo != *brand.Logo) {
					missing := domain.Reject(400, "invalid_param", "Upload file not found.")
					if uuid.Validate(logo) != nil {
						return missing
					}
					id, err := q.LockWorkspaceLogo(ctx, sqlc.LockWorkspaceLogoParams{FileID: logo, Tenant: sc.ID})
					if err != nil {
						return notFound(err, missing)
					}
					if id != logo {
						return missing
					}
				}
				brand.Logo = in.Logo
			}
			encoded, err := json.Marshal(brand)
			if err != nil {
				return err
			}
			raw := string(encoded)
			sc.CustomConfig = &raw
		}
		return q.ChangeWorkspaceConfig(ctx, sqlc.ChangeWorkspaceConfigParams{Tenant: sc.ID, Name: sc.Name, Config: sc.CustomConfig})
	})
	return sc, err
}
