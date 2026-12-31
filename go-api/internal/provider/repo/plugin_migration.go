package repo

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// WalkMigrationTenants releases the result before dispatching a page of
// workers. The UUID tie-breaker covers tenants created in the same second.
func (s *Store) WalkMigrationTenants(ctx context.Context, until time.Time, visit func([]string) error) error {
	q := sqlc.New(s.Pool)
	args := sqlc.PluginMigrationTenantsParams{UntilTime: pgtype.Timestamp{Time: until.UTC(), Valid: true}}
	for {
		rows, err := q.PluginMigrationTenants(ctx, args)
		if err != nil || len(rows) == 0 {
			return err
		}
		tenants := make([]string, 0, len(rows))
		for _, row := range rows {
			tenants = append(tenants, row.Tenant)
		}
		if err = visit(tenants); err != nil {
			return err
		}
		last := rows[len(rows)-1]
		args.AfterID, args.AfterTime = last.Tenant, last.CreatedAt
	}
}

func (s *Store) PluginInventory(ctx context.Context, tenant string) (domain.PluginInventory, error) {
	ids := domain.PluginIDs{}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		providers, err := q.PluginMigrationProviders(ctx, tenant)
		if err != nil {
			return err
		}
		for _, p := range providers {
			if err = ids.AddProvider(p.Name, p.Tool); err != nil {
				return err
			}
		}
		graphs := sqlc.PluginMigrationGraphsParams{Tenant: tenant}
		for {
			rows, err := q.PluginMigrationGraphs(ctx, graphs)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				if err = ids.AddGraph(row.Graph); err != nil {
					return err
				}
				graphs.AfterID = row.ID
			}
		}
		agents := sqlc.PluginMigrationAgentsParams{Tenant: tenant}
		for {
			rows, err := q.PluginMigrationAgents(ctx, agents)
			if err != nil || len(rows) == 0 {
				return err
			}
			for _, row := range rows {
				if err = ids.AddAgent(row.Mode, row.Settings); err != nil {
					return err
				}
				agents.AfterID = row.ID
			}
		}
	})
	if err != nil {
		return domain.PluginInventory{}, err
	}
	return ids.Inventory(tenant), nil
}

func (s *Store) CheckPluginMigrationTargets(ctx context.Context, tenants []string) error {
	q := sqlc.New(s.Pool)
	for batch := range slices.Chunk(tenants, 1000) {
		n, err := q.CountPluginMigrationTargets(ctx, batch)
		if err != nil {
			return err
		}
		if n != int64(len(batch)) {
			return domain.ErrMissing
		}
	}
	return nil
}
