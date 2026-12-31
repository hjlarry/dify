package repo

import (
	"context"
	"reflect"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SourceTargets(ctx context.Context, after domain.SourceMigrationTarget) ([]domain.SourceMigrationTarget, error) {
	rows, err := sqlc.New(s.Pool).LegacySourceWorkspaces(ctx, sqlc.LegacySourceWorkspacesParams{AfterTenant: after.Tenant, AfterProvider: after.Provider})
	if err != nil {
		return nil, err
	}
	out := make([]domain.SourceMigrationTarget, len(rows))
	for i, r := range rows {
		out[i] = domain.SourceMigrationTarget{Tenant: r.Tenant, Provider: r.Provider}
	}
	return out, nil
}

func sourceSnapshot(ctx context.Context, q *sqlc.Queries, tenant string, p domain.SourceProvider) (v domain.SourceSnapshot, err error) {
	v.Public, err = q.LegacySourcePublicKey(ctx, tenant)
	if err != nil {
		return v, err
	}
	if p.Name == "notion_datasource" {
		rows, err := q.LegacyNotionBindings(ctx, tenant)
		if err != nil {
			return v, err
		}
		for _, r := range rows {
			v.Bindings = append(v.Bindings, domain.LegacyBinding{ID: r.ID, AccessToken: r.AccessToken, Settings: r.Info})
		}
	} else {
		rows, err := q.LegacyWebsiteBindings(ctx, sqlc.LegacyWebsiteBindingsParams{Tenant: tenant, Provider: p.Name})
		if err != nil {
			return v, err
		}
		for _, r := range rows {
			v.Bindings = append(v.Bindings, domain.LegacyBinding{ID: r.ID, Settings: r.Sealed})
		}
	}
	v.Existing, err = sourceRows(ctx, q, domain.Scope{Tenant: tenant}, p, "", true, false)
	return v, err
}

func (s *Store) SourceSnapshot(ctx context.Context, tenant string, p domain.SourceProvider) (domain.SourceSnapshot, error) {
	return sourceSnapshot(ctx, sqlc.New(s.Pool), tenant, p)
}

// No database locks span remote key access or plugin installation. Re-read
// the inputs with shared row locks before atomically inserting this group.
func (s *Store) MigrateSources(ctx context.Context, tenant string, p domain.SourceProvider, before domain.SourceSnapshot, rows []domain.SourceCredential) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		current, err := sourceSnapshot(ctx, q, tenant, p)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(before, current) {
			return domain.ErrSourceCredential
		}
		for _, r := range rows {
			if err = q.InsertMigratedCredential(ctx, sqlc.InsertMigratedCredentialParams{
				ID: r.ID, Tenant: tenant, Plugin: p.Plugin, Provider: p.Name, Kind: r.AuthType, Name: r.Name,
				Sealed: []byte(r.Sealed), Avatar: value(r.Avatar),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}
