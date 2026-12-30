package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// ActivateForEnterprise may initialize a missing binding. The workspace lock
// serializes this with console writes. Match a concurrent external insert only
// when it selected the same credential and preference.
func (s *Store) ActivateForEnterprise(ctx context.Context, tenant string, t domain.Target, id string) error {
	if !t.Valid() || uuid.Validate(id) != nil {
		return domain.ErrInvalid
	}
	err := s.write(ctx, domain.Scope{Tenant: tenant}, func(q *sqlc.Queries) error {
		var err error
		if t.Model == "" {
			_, err = q.LockEnterpriseProviderCredential(ctx, sqlc.LockEnterpriseProviderCredentialParams{Tenant: tenant, Names: t.Provider.Names(), Credential: id})
		} else {
			_, err = q.LockEnterpriseModelCredential(ctx, sqlc.LockEnterpriseModelCredentialParams{Tenant: tenant, Names: t.Provider.Names(), Credential: id, Model: t.Model, Types: domain.TypeNames(t.Type)})
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrCredentialMissing
		}
		if err != nil {
			return err
		}
		rows, err := q.ListProviderBindings(ctx, tenant)
		if err != nil {
			return err
		}
		state := domain.NewConfiguration()
		applyBindings(state, rows)
		return selectKey(ctx, q, tenant, t, state.Custom[t], id)
	})
	var conflict *pgconn.PgError
	if !errors.As(err, &conflict) || conflict.Code != "23505" || (conflict.ConstraintName != "unique_provider_model_name" && conflict.ConstraintName != "unique_provider_name_type_quota") {
		return err
	}
	state, err := s.Read(ctx, domain.Scope{Tenant: tenant})
	if err != nil {
		return err
	}
	active := state.Custom[t]
	if !active.Valid || active.CredentialID != id || t.Model == "" && state.Preferred[t.Provider] != "custom" {
		return domain.ErrCredentialChanged
	}
	return nil
}

func (s *Store) RuntimeProviderCredential(ctx context.Context, tenant string, provider domain.ID, id string) (string, error) {
	value, err := sqlc.New(s.Pool).RuntimeProviderCredential(ctx, sqlc.RuntimeProviderCredentialParams{Tenant: tenant, Names: provider.Names(), Credential: id})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && value == "" {
		return "", domain.ErrCredentialMissing
	}
	return value, err
}

func (s *Store) RuntimeBuiltinCredential(ctx context.Context, tenant, provider, id string) (domain.ToolCredential, error) {
	row, err := sqlc.New(s.Pool).RuntimeBuiltinCredential(ctx, sqlc.RuntimeBuiltinCredentialParams{Tenant: tenant, Provider: provider, Credential: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ToolCredential{}, domain.ErrCredentialMissing
	}
	return domain.ToolCredential{ID: id, Provider: provider, Kind: row.CredentialType, Sealed: row.Sealed}, err
}
