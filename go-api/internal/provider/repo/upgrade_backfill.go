package repo

import (
	"context"
	"errors"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) CountUpgradeCandidates(ctx context.Context, limit int32) (int64, error) {
	return sqlc.New(s.Pool).PluginUpgradeCandidateCount(ctx, sqlc.PluginUpgradeCandidateCountParams{CategoryCount: int32(len(domain.PluginCategories())), MaxRows: limit})
}

func (s *Store) UpgradeCandidates(ctx context.Context, after string, batch int32) ([]string, error) {
	return sqlc.New(s.Pool).PluginUpgradeCandidates(ctx, sqlc.PluginUpgradeCandidatesParams{CategoryCount: int32(len(domain.PluginCategories())), AfterID: after, Batch: batch})
}

func (s *Store) UpgradePolicies(ctx context.Context, tenant string) (domain.UpgradePolicies, error) {
	return readPolicies(ctx, sqlc.New(s.Pool), tenant)
}

func readPolicies(ctx context.Context, q *sqlc.Queries, tenant string) (domain.UpgradePolicies, error) {
	rows, err := q.PluginUpgradePolicies(ctx, tenant)
	if err != nil {
		return nil, err
	}
	policies := make(domain.UpgradePolicies, 0, len(rows))
	for _, row := range rows {
		u, err := decodeUpgrade(row.StrategySetting, row.UpgradeTimeOfDay, row.UpgradeMode, row.ExcludePlugins, row.IncludePlugins)
		if err != nil {
			return nil, err
		}
		if !domain.ValidCategory(row.Category) {
			return nil, domain.ErrProtocol
		}
		policies = append(policies, domain.UpgradePolicy{Category: row.Category, UpgradeSettings: u})
	}
	return policies, nil
}

// Never hold a database connection while loading the daemon catalog. Check
// for edits made during the request, including inserts of missing categories.
// A conflicting upsert after the snapshot aborts the entire tenant batch.
func (s *Store) BackfillUpgrades(ctx context.Context, tenant string, original domain.UpgradePolicies, installed map[string]string) (int, error) {
	if original.NeedsCatalog() && installed == nil {
		return 0, domain.ErrDaemon
	}
	changes, created := original.Backfill(tenant, installed)
	if len(changes) == 0 {
		return 0, nil
	}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		current, err := readPolicies(ctx, q, tenant)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, original) {
			return errors.New("plugin upgrade settings changed during backfill")
		}
		for _, p := range changes {
			if err := saveUpgrade(ctx, q, tenant, p.Category, p.UpgradeSettings); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return created, nil
}
