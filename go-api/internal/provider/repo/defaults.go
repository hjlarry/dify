package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ClaimPluginDefaults(ctx context.Context) (*domain.PluginDefaults, error) {
	lease := uuid.NewString()
	row, err := sqlc.New(s.Pool).ClaimPluginDefaults(ctx, lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &domain.PluginDefaults{Tenant: row.Tenant, Lease: lease, Task: row.TaskID, PluginIDs: row.PluginIds, Identifiers: row.Identifiers, Attempt: row.Attempt}, nil
}

func defaultResult(n int64, err error) error {
	if err == nil && n != 1 {
		return domain.ErrDefaultLease
	}
	return err
}

func (s *Store) PinDefaultPackages(ctx context.Context, job domain.PluginDefaults, ids []string) error {
	if len(ids) == 0 {
		return domain.ErrInvalid
	}
	return defaultResult(sqlc.New(s.Pool).PinDefaultPackages(ctx, sqlc.PinDefaultPackagesParams{Tenant: job.Tenant, Lease: job.Lease, Identifiers: ids}))
}

func (s *Store) AwaitDefaultInstall(ctx context.Context, job domain.PluginDefaults, task string) error {
	if uuid.Validate(task) != nil {
		return domain.ErrInvalid
	}
	return defaultResult(sqlc.New(s.Pool).AwaitDefaultInstall(ctx, sqlc.AwaitDefaultInstallParams{Tenant: job.Tenant, Lease: job.Lease, Task: task}))
}

func (s *Store) RetryPluginDefaults(ctx context.Context, job domain.PluginDefaults) error {
	return defaultResult(sqlc.New(s.Pool).RetryPluginDefaults(ctx, sqlc.RetryPluginDefaultsParams{Tenant: job.Tenant, Lease: job.Lease}))
}

// A failed installer may still have made some providers available. Commit the
// valid defaults and the outcome together, guarded by the current lease.
func (s *Store) FinishPluginDefaults(ctx context.Context, job domain.PluginDefaults, models []domain.InitialModel, failure string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.LockPluginDefaults(ctx, sqlc.LockPluginDefaultsParams{Tenant: job.Tenant, Lease: job.Lease})
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrDefaultLease
		}
		if err != nil {
			return err
		}
		for _, m := range models {
			if m.Automatic {
				if m.Type != "llm" {
					return domain.ErrInvalid
				}
				err = q.InitializeDefaultLLM(ctx, sqlc.InitializeDefaultLLMParams{Tenant: job.Tenant, Provider: m.Provider, Model: m.Model})
			} else {
				err = q.SetWorkspaceDefaultModel(ctx, sqlc.SetWorkspaceDefaultModelParams{Tenant: job.Tenant, Provider: m.Provider, Model: m.Model, ModelType: m.Type})
			}
			if err != nil {
				return err
			}
		}
		if failure != "" {
			return defaultResult(q.FailPluginDefaults(ctx, sqlc.FailPluginDefaultsParams{Tenant: job.Tenant, Lease: job.Lease, Reason: failure}))
		}
		return defaultResult(q.CompletePluginDefaults(ctx, sqlc.CompletePluginDefaultsParams{Tenant: job.Tenant, Lease: job.Lease}))
	})
}

func (s *Store) HasDefaultLLM(ctx context.Context, tenant string) (bool, error) {
	models, err := sqlc.New(s.Pool).WorkspaceDefaultModels(ctx, tenant)
	if err != nil {
		return false, err
	}
	for _, m := range models {
		if domain.NormalizeType(m.ModelType) == "llm" {
			return true, nil
		}
	}
	return false, nil
}
