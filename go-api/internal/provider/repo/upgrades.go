package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// The release selects [UTC time - 30 seconds, UTC time + 870 seconds)
// without wrapping at midnight. Round up to the first integral strategy time.
func upgradeWindow(at time.Time) int32 {
	utc := at.UTC()
	seconds := utc.Hour()*3600 + utc.Minute()*60 + utc.Second()
	if at.Nanosecond() > 0 {
		seconds++
	}
	return int32(seconds - 30)
}

func (s *Store) HasPluginUpgrades(ctx context.Context, anchor time.Time) (bool, error) {
	q := sqlc.New(s.Pool)
	if err := q.PurgePluginUpgrades(ctx); err != nil {
		return false, err
	}
	return q.HasPluginUpgrades(ctx, upgradeWindow(anchor))
}

func (s *Store) SchedulePluginUpgrades(ctx context.Context, anchor time.Time) (int64, error) {
	return sqlc.New(s.Pool).SchedulePluginUpgrades(ctx, sqlc.SchedulePluginUpgradesParams{
		WindowStart: upgradeWindow(anchor), Anchor: pgtype.Timestamptz{Time: anchor, Valid: true},
	})
}

// Serialize only admission. With READ COMMITTED the second statement sees
// all leases granted by the previous holder. No locks span network calls.
func (s *Store) ClaimPluginUpgrade(ctx context.Context) (*domain.PluginUpgrade, error) {
	job := domain.PluginUpgrade{Lease: uuid.NewString()}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockPluginUpgradeAdmission(ctx); err != nil {
			return err
		}
		row, err := q.ClaimPluginUpgrade(ctx, job.Lease)
		if err != nil {
			return err
		}
		job.Tenant, job.Category = row.Tenant, row.Category
		if json.Unmarshal(row.Settings, &job.Settings) != nil {
			job.Settings = domain.UpgradeSettings{}
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (s *Store) FinishPluginUpgrade(ctx context.Context, j domain.PluginUpgrade) error {
	n, err := sqlc.New(s.Pool).FinishPluginUpgrade(ctx, sqlc.FinishPluginUpgradeParams{Tenant: j.Tenant, Category: j.Category, Lease: j.Lease})
	if err == nil && n != 1 {
		return errors.New("plugin upgrade lease lost")
	}
	return err
}
