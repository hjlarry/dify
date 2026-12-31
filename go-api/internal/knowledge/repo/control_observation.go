package repo

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) RecordSmoke(ctx context.Context, tenant string, version int64, in control.CutoverSmokeResultsInput) error {
	if in.Tenant != tenant {
		return errors.New("smoke evidence belongs to a different workspace")
	}
	stamp, err := time.Parse(time.RFC3339Nano, in.At)
	if err != nil {
		return err
	}
	results, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return expectTransition(sqlc.New(s.Pool).RecordCutoverSmoke(ctx, sqlc.RecordCutoverSmokeParams{
		Tenant: tenant, Version: version, Stamp: controlStamp(stamp), Results: results,
	}))
}

func (s *Store) StartObservation(ctx context.Context, tenant string, version int64, start, end, expiry time.Time) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		l, err := q.LockControlLedger(ctx, tenant)
		if err != nil {
			return err
		}
		if !control.SmokePassed(l.SmokeResults) {
			return errors.New("all seven production smoke checks and references are required")
		}
		return expectTransition(q.BeginCutoverObservation(ctx, sqlc.BeginCutoverObservationParams{
			Tenant: tenant, Version: version, StartAt: controlStamp(start), EndsAt: controlStamp(end), ExpiresAt: controlStamp(expiry),
		}))
	})
}

func (s *Store) CompleteObservation(ctx context.Context, tenant string, version int64, observed time.Time) error {
	return expectTransition(sqlc.New(s.Pool).FinishCutoverObservation(ctx, sqlc.FinishCutoverObservationParams{
		Tenant: tenant, Version: version, Observed: controlStamp(observed),
	}))
}

func (s *Store) RollbackCutover(ctx context.Context, tenant string, version int64, stamp time.Time) error {
	return expectTransition(sqlc.New(s.Pool).PauseCutoverTraffic(ctx, sqlc.PauseCutoverTrafficParams{
		Tenant: tenant, Version: version, Stamp: controlStamp(stamp),
	}))
}
