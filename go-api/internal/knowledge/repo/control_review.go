package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func controlStamp(t time.Time) pgtype.Timestamp {
	return pgtype.Timestamp{Time: t.UTC().Truncate(time.Microsecond), Valid: !t.IsZero()}
}

func (s *Store) ReviewControl(ctx context.Context, in control.Review) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		l, err := q.LockControlInventory(ctx, in.Tenant)
		if err != nil {
			return err
		}
		row, err := q.ReadControlReview(ctx, sqlc.ReadControlReviewParams{Tenant: in.Tenant, Ledger: l.ID, Shadow: in.Shadow, ItemKey: in.Key})
		if err != nil {
			return missing(err, errors.New("migration issue or shadow difference not found"))
		}
		next, err := in.NextStatus(row.Kind, row.Status, row.Allowed)
		if err != nil || next == row.Status {
			return err
		}
		p := sqlc.ReviewControlIssueParams{Tenant: in.Tenant, Ledger: l.ID, ItemKey: in.Key, Actor: in.Actor, Stamp: controlStamp(in.At), PriorStatus: row.Status, NextStatus: next, Approve: in.Approve}
		if in.Shadow {
			return expectTransition(q.ReviewControlDiff(ctx, sqlc.ReviewControlDiffParams(p)))
		}
		return expectTransition(q.ReviewControlIssue(ctx, p))
	})
}

func (s *Store) StartShadow(ctx context.Context, tenant string, version int64, stamp time.Time) error {
	if stamp.After(time.Now()) {
		return errors.New("shadow start cannot be in the future")
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockControlInventory(ctx, tenant); err != nil {
			return err
		}
		return expectTransition(q.StartControlShadow(ctx, sqlc.StartControlShadowParams{Tenant: tenant, Version: version, Stamp: controlStamp(stamp)}))
	})
}
