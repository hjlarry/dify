package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type Store struct {
	Pool           *pgxpool.Pool
	Cache          *redis.Client
	Prefix, Secret string
}

var _ domain.Store = (*Store)(nil)

func (s *Store) Read(ctx context.Context, scope domain.Scope) (domain.Configuration, error) {
	var config domain.Configuration
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		config, err = read(ctx, sqlc.New(tx), scope)
		return err
	})
	return config, err
}

func target(provider, model, typ string) (domain.Target, bool) {
	id, err := domain.ParseID(provider)
	t := domain.Target{Provider: id, Model: model, Type: domain.NormalizeType(typ)}
	return t, err == nil && t.Valid()
}

func read(ctx context.Context, q *sqlc.Queries, s domain.Scope) (domain.Configuration, error) {
	c := domain.NewConfiguration()
	credentials, err := q.ListProviderCredentials(ctx, sqlc.ListProviderCredentialsParams{Tenant: s.Tenant, Actor: s.Account})
	if err != nil {
		return c, err
	}
	for _, r := range credentials {
		if key, ok := target(r.ProviderName, r.ModelName, r.ModelType); ok {
			c.Saved[key] = append(c.Saved[key], domain.Credential{ID: r.ID, Name: r.CredentialName, Encrypted: r.EncryptedConfig})
		}
	}
	bindings, err := q.ListProviderBindings(ctx, s.Tenant)
	if err != nil {
		return c, err
	}
	applyBindings(c, bindings)
	prefs, err := q.ProviderPreferences(ctx, s.Tenant)
	if err != nil {
		return c, err
	}
	for _, r := range prefs {
		if id, err := domain.ParseID(r.ProviderName); err == nil {
			c.Preferred[id] = r.PreferredProviderType
		}
	}
	settings, err := q.ProviderModelSettings(ctx, s.Tenant)
	if err != nil {
		return c, err
	}
	for _, r := range settings {
		if key, ok := target(r.ProviderName, r.ModelName, r.ModelType); ok {
			c.Enabled[key] = r.Enabled
		}
	}
	defaults, err := q.WorkspaceDefaultModels(ctx, s.Tenant)
	if err != nil {
		return c, err
	}
	for _, r := range defaults {
		if key, ok := target(r.ProviderName, r.ModelName, r.ModelType); ok {
			c.Defaults[key.Type] = key
		}
	}
	return c, nil
}

// Credential validation (including plugin network calls) happens before this
// short transaction. Serialize mutations per workspace, including when no
// provider, default or model row exists yet.
func (s *Store) write(ctx context.Context, scope domain.Scope, fn func(*sqlc.Queries) error) error {
	if uuid.Validate(scope.Tenant) != nil {
		return domain.ErrInvalid
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockProviderConfiguration(ctx, scope.Tenant); err != nil {
			return err
		}
		return fn(q)
	})
}

func prefer(ctx context.Context, q *sqlc.Queries, tenant string, id domain.ID, kind string) error {
	if id.Check("") != nil || kind != "custom" && kind != "system" {
		return domain.ErrInvalid
	}
	n, err := q.ChangeProviderPreference(ctx, sqlc.ChangeProviderPreferenceParams{Tenant: tenant, Names: id.Names(), Preference: kind})
	if err != nil || n != 0 {
		return err
	}
	return q.AddProviderPreference(ctx, sqlc.AddProviderPreferenceParams{ID: uuid.NewString(), Tenant: tenant, Provider: id.String(), Preference: kind})
}

func (s *Store) Prefer(ctx context.Context, scope domain.Scope, id domain.ID, kind string) error {
	return s.write(ctx, scope, func(q *sqlc.Queries) error { return prefer(ctx, q, scope.Tenant, id, kind) })
}

func (s *Store) SetEnabled(ctx context.Context, scope domain.Scope, t domain.Target, enabled bool) error {
	if !t.Valid() || t.Model == "" {
		return domain.ErrInvalid
	}
	return s.write(ctx, scope, func(q *sqlc.Queries) error {
		n, err := q.ChangeModelEnabled(ctx, sqlc.ChangeModelEnabledParams{Tenant: scope.Tenant, Names: t.Provider.Names(), Model: t.Model, Types: domain.TypeNames(t.Type), Enabled: enabled})
		if err != nil || n != 0 {
			return err
		}
		return q.AddModelSetting(ctx, sqlc.AddModelSettingParams{Tenant: scope.Tenant, Provider: t.Provider.String(), Model: t.Model, ModelType: t.Type, Enabled: enabled})
	})
}

func setDefault(ctx context.Context, q *sqlc.Queries, tenant string, m domain.Target) error {
	return q.SetWorkspaceDefaultModel(ctx, sqlc.SetWorkspaceDefaultModelParams{Tenant: tenant, Provider: m.Provider.String(), ModelType: m.Type, Model: m.Model})
}

// SetDefault changes only the selected type. Reading and replacing the current
// set here would lose concurrent changes to other model types.
func (s *Store) SetDefault(ctx context.Context, scope domain.Scope, m domain.Target) error {
	if !m.Valid() || m.Model == "" {
		return domain.ErrInvalid
	}
	return s.write(ctx, scope, func(q *sqlc.Queries) error { return setDefault(ctx, q, scope.Tenant, m) })
}

func (s *Store) ReplaceDefaults(ctx context.Context, scope domain.Scope, models []domain.Target) error {
	types := []string{}
	seen := map[string]bool{}
	for _, m := range models {
		if !m.Valid() || m.Model == "" || seen[m.Type] {
			return domain.ErrInvalid
		}
		types = append(types, m.Type)
		seen[m.Type] = true
	}
	return s.write(ctx, scope, func(q *sqlc.Queries) error {
		if err := q.DropOtherDefaultModels(ctx, sqlc.DropOtherDefaultModelsParams{Tenant: scope.Tenant, Types: types}); err != nil {
			return err
		}
		for _, m := range models {
			if err := setDefault(ctx, q, scope.Tenant, m); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClearEndpointCache removes a legacy entry during upgrades. Decrypted
// endpoint data is not written back to the shared Redis cache.
func (s *Store) ClearEndpointCache(ctx context.Context, tenant, identity string) error {
	return s.Cache.Del(ctx, s.key("endpoint_credentials:tenant_id:"+tenant+":id:endpoint."+identity)).Err()
}

func applyBindings(c domain.Configuration, bindings []sqlc.ListProviderBindingsRow) {
	canonical := map[domain.Target]bool{}
	for _, r := range bindings {
		key, ok := target(r.ProviderName, r.ModelName, r.ModelType)
		if !ok {
			continue
		}
		b := domain.Binding{ID: r.ID, CredentialID: r.CredentialID, Valid: r.IsValid}
		if r.ProviderType == "system" {
			c.System[key.Provider] = append(c.System[key.Provider], domain.Quota{Binding: b, Name: r.QuotaType, Limit: r.QuotaLimit, Used: r.QuotaUsed})
		} else if r.ProviderType == "custom" && !canonical[key] {
			c.Custom[key] = b
			canonical[key] = r.ProviderName == key.Provider.String() && r.ModelType == key.Type
		}
	}
}
