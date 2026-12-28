package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Permissions(ctx context.Context, tenant string) (domain.PluginPermissions, error) {
	row, err := sqlc.New(s.Pool).PluginPermissions(ctx, tenant)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PluginPermissions{Install: "admins", Debug: "everyone"}, nil
	}
	return domain.PluginPermissions{Install: row.InstallPermission, Debug: row.DebugPermission}, err
}

func (s *Store) SavePermissions(ctx context.Context, tenant string, p domain.PluginPermissions) error {
	if !p.Valid() {
		return domain.ErrInvalid
	}
	return sqlc.New(s.Pool).StorePluginPermissions(ctx, sqlc.StorePluginPermissionsParams{ID: uuid.NewString(), Tenant: tenant, InstallPermission: p.Install, DebugPermission: p.Debug})
}
