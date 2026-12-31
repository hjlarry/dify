package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ModelTypeTenants(ctx context.Context, table string, legacy []string) ([]string, error) {
	return sqlc.New(s.Pool).LegacyTypeTenants(ctx, sqlc.LegacyTypeTenantsParams{TableName: table, Kinds: legacy})
}

func (s *Store) ModelTypeGroups(ctx context.Context, tenant, table string, legacy []string) ([]domain.ModelTypeKey, error) {
	rows, err := sqlc.New(s.Pool).LegacyTypeGroups(ctx, sqlc.LegacyTypeGroupsParams{Tenant: tenant, TableName: table, Kinds: legacy})
	if err != nil {
		return nil, err
	}
	out := make([]domain.ModelTypeKey, len(rows))
	for i, r := range rows {
		out[i] = domain.ModelTypeKey{Tenant: tenant, Table: table, ID: r.ID, Provider: r.Provider, Model: r.Model, Credential: r.Credential, Kind: domain.NormalizeType(r.Kind)}
	}
	return out, nil
}

func modelRowCount(want int, n int64, err error) error {
	if err != nil {
		return err
	}
	if n != int64(want) {
		return errors.New("model group changed during migration")
	}
	return nil
}

func removeDuplicateModels(ctx context.Context, q *sqlc.Queries, k domain.ModelTypeKey, losers []string) error {
	if len(losers) == 0 {
		return nil
	}
	var n int64
	var err error
	switch k.Table {
	case domain.ModelRows:
		n, err = q.RemoveDuplicateProviderModels(ctx, sqlc.RemoveDuplicateProviderModelsParams{Tenant: k.Tenant, Losers: losers})
	case domain.DefaultRows:
		n, err = q.RemoveDuplicateDefaultModels(ctx, sqlc.RemoveDuplicateDefaultModelsParams{Tenant: k.Tenant, Losers: losers})
	case domain.SettingRows:
		n, err = q.RemoveDuplicateModelSettings(ctx, sqlc.RemoveDuplicateModelSettingsParams{Tenant: k.Tenant, Losers: losers})
	case domain.CredentialRows:
		n, err = q.RemoveDuplicateModelCredentials(ctx, sqlc.RemoveDuplicateModelCredentialsParams{Tenant: k.Tenant, Losers: losers})
	default:
		return domain.ErrInvalid
	}
	return modelRowCount(len(losers), n, err)
}

func updateModelType(ctx context.Context, q *sqlc.Queries, k domain.ModelTypeKey, row domain.ModelTypeRecord) error {
	if row.Kind == k.Kind {
		return nil
	}
	var n int64
	var err error
	switch k.Table {
	case domain.ModelRows:
		n, err = q.CanonicalizeProviderModels(ctx, sqlc.CanonicalizeProviderModelsParams{Tenant: k.Tenant, ID: row.ID, Canonical: k.Kind, Legacy: row.Kind})
	case domain.DefaultRows:
		n, err = q.CanonicalizeDefaultModels(ctx, sqlc.CanonicalizeDefaultModelsParams{Tenant: k.Tenant, ID: row.ID, Canonical: k.Kind, Legacy: row.Kind})
	case domain.SettingRows:
		n, err = q.CanonicalizeModelSettings(ctx, sqlc.CanonicalizeModelSettingsParams{Tenant: k.Tenant, ID: row.ID, Canonical: k.Kind, Legacy: row.Kind})
	case domain.CredentialRows:
		n, err = q.CanonicalizeModelCredentials(ctx, sqlc.CanonicalizeModelCredentialsParams{Tenant: k.Tenant, ID: row.ID, Canonical: k.Kind, Legacy: row.Kind})
	default:
		return domain.ErrInvalid
	}
	return modelRowCount(1, n, err)
}

// Lock and merge exactly one business key. Repoint models before removing
// credentials, and release SQL locks before contacting Redis.
func (s *Store) MigrateModelTypeGroup(ctx context.Context, k domain.ModelTypeKey, apply bool) (plan domain.ModelTypePlan, err error) {
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.SetModelGroupLockTimeout(ctx); err != nil {
			return err
		}
		rows, err := q.LockLegacyTypeGroup(ctx, sqlc.LockLegacyTypeGroupParams{Tenant: k.Tenant, TableName: k.Table, Provider: k.Provider, Model: k.Model, Credential: k.Credential, Kinds: domain.TypeNames(k.Kind)})
		if err != nil {
			return err
		}
		group := make([]domain.ModelTypeRecord, len(rows))
		for i, r := range rows {
			group[i] = domain.ModelTypeRecord{ID: r.ID, Kind: r.Kind, Updated: r.UpdatedAt.Time, Original: r.Original}
		}
		plan = domain.PlanModelTypes(k.Kind, group)
		if plan.Winner.ID == "" {
			return nil
		}
		losers := make([]string, len(plan.Losers))
		for i, r := range plan.Losers {
			losers[i] = r.ID
		}
		if k.Table == domain.CredentialRows && len(losers) > 0 {
			links, err := q.LockLegacyCredentialLinks(ctx, sqlc.LockLegacyCredentialLinksParams{Tenant: k.Tenant, Losers: losers})
			if err != nil {
				return err
			}
			ids := make([]string, len(links))
			for i, r := range links {
				ids[i] = r.ID
				plan.Links = append(plan.Links, domain.ModelCredentialLink{ID: r.ID, Credential: r.Credential})
			}
			if apply && len(ids) > 0 {
				n, err := q.RelinkLegacyCredentials(ctx, sqlc.RelinkLegacyCredentialsParams{Tenant: k.Tenant, Losers: losers, ModelIds: ids, Winner: plan.Winner.ID})
				if err = modelRowCount(len(ids), n, err); err != nil {
					return err
				}
			}
		}
		if !apply {
			return nil
		}
		if err = removeDuplicateModels(ctx, q, k, losers); err != nil {
			return err
		}
		return updateModelType(ctx, q, k, plan.Winner)
	})
	var sqlErr *pgconn.PgError
	if errors.As(err, &sqlErr) && sqlErr.Code == "55P03" {
		return domain.ModelTypePlan{Locked: true}, nil
	}
	if err != nil || !apply {
		return plan, err
	}
	ids := plan.CacheIDs(k)
	if len(ids) != 0 {
		keys := make([]string, len(ids))
		for i, id := range ids {
			keys[i] = s.key("provider_model_credentials:v2:tenant_id:" + k.Tenant + ":id:" + id)
		}
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		plan.CacheFailed = s.Cache == nil || s.Cache.Del(settle, keys...).Err() != nil
	}
	return plan, nil
}
