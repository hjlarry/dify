package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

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

func (s *Store) PluginAutoUpgrade(ctx context.Context, tenant, category string) (domain.UpgradeSettings, error) {
	row, err := sqlc.New(s.Pool).PluginAutoUpgrade(ctx, sqlc.PluginAutoUpgradeParams{Tenant: tenant, Category: category})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.AbsentUpgrade(tenant), nil
	}
	if err != nil {
		return domain.UpgradeSettings{}, err
	}
	out := domain.UpgradeSettings{Setting: row.StrategySetting, Time: row.UpgradeTimeOfDay, Mode: row.UpgradeMode}
	if json.Unmarshal(row.ExcludePlugins, &out.Exclude) != nil || json.Unmarshal(row.IncludePlugins, &out.Include) != nil || !out.Valid() {
		return domain.UpgradeSettings{}, domain.ErrProtocol
	}
	return out, nil
}

func (s *Store) SavePluginAutoUpgrade(ctx context.Context, tenant, category string, u domain.UpgradeSettings) error {
	if !u.Valid() || !domain.ValidCategory(category) {
		return domain.ErrInvalid
	}
	exclude, err := json.Marshal(u.Exclude)
	if err != nil {
		return err
	}
	include, err := json.Marshal(u.Include)
	if err != nil {
		return err
	}
	return sqlc.New(s.Pool).SetPluginAutoUpgrade(ctx, sqlc.SetPluginAutoUpgradeParams{
		Tenant: tenant, Category: category, StrategySetting: u.Setting, UpgradeTimeOfDay: u.Time, UpgradeMode: u.Mode,
		ExcludePlugins: exclude, IncludePlugins: include,
	})
}

func (s *Store) ExcludePluginUpgrade(ctx context.Context, tenant, category, id string) error {
	if !domain.ValidCategory(category) || !domain.ValidPluginID(id) {
		return domain.ErrInvalid
	}
	return sqlc.New(s.Pool).ExcludePluginUpgrade(ctx, sqlc.ExcludePluginUpgradeParams{Tenant: tenant, Category: category, Plugin: id})
}

func (s *Store) RemovePluginCredentials(ctx context.Context, tenant, plugin string) error {
	if !domain.ValidPluginID(plugin) {
		return domain.ErrPluginIdentity
	}
	var bindings []string
	err := s.write(ctx, domain.Scope{Tenant: tenant}, func(q *sqlc.Queries) error {
		var err error
		bindings, err = q.RemovePluginProviderCredentials(ctx, sqlc.RemovePluginProviderCredentialsParams{Tenant: tenant, Prefix: plugin + "/"})
		return err
	})
	if err != nil || s.Cache == nil {
		return err
	}
	pipe := s.Cache.Pipeline()
	for _, id := range bindings {
		pipe.Del(ctx, s.key("provider_credentials:v2:tenant_id:"+tenant+":id:"+id))
	}
	for _, source := range []string{"preferred_model_providers", "provider_credentials"} {
		key := s.key("provider_configurations:tenant:" + tenant + ":source:" + source + ":version")
		pipe.Incr(ctx, key)
		pipe.Expire(ctx, key, 6*time.Minute)
	}
	_, _ = pipe.Exec(ctx)
	return nil
}
