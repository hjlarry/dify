package repo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func traceTime(t time.Time) pgtype.Timestamp {
	return pgtype.Timestamp{Time: t.UTC(), Valid: !t.IsZero()}
}

func (s *Store) changeDelivery(ctx context.Context, ref domain.TraceRunRef, result domain.TraceExportResult, change func(*domain.TraceDelivery, domain.TraceCollection, time.Time) error) error {
	if ref.ID == "" {
		return domain.ErrTraceRunMissing
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.LockTraceDelivery(ctx, sqlc.LockTraceDeliveryParams{Run: ref.ID, Tenant: ref.Tenant, App: ref.App})
		if err != nil {
			return missing(err, domain.ErrTraceRunMissing)
		}
		c, err := q.TraceCollectionState(ctx, sqlc.TraceCollectionStateParams{Run: ref.ID, Tenant: ref.Tenant, App: ref.App})
		if err != nil {
			return err
		}
		original := domain.TraceDelivery{
			State: row.State, Token: row.Token, Code: row.Code, Attempts: row.Attempts,
			Started: row.ExportStartedAt.Time, Heartbeat: row.ExportHeartbeatAt.Time, Next: row.NextAttemptAt.Time,
		}
		d := original
		now := time.Now().UTC()
		err = change(&d, domain.TraceCollection{
			HasPayload: row.HasPayload, Terminal: row.TerminalAt.Time, Owner: c.OwnerExists,
			Pending: c.Pending, RequiredPending: c.RequiredPending,
		}, now)
		if err != nil || d == original {
			return err
		}
		p := sqlc.SaveTraceDeliveryParams{
			Run: ref.ID, Status: d.State, Token: d.Token, Code: d.Code, Attempts: d.Attempts,
			Started: traceTime(d.Started), Heartbeat: traceTime(d.Heartbeat), Due: traceTime(d.Next), At: traceTime(now),
		}
		if d.State == "accepted" {
			p.ProviderID = result.ProviderID
			p.Url = result.TraceURL
			p.Links = []byte("{}")
			if result.SpanURLs != nil {
				p.Links, err = json.Marshal(result.SpanURLs)
				if err != nil {
					return err
				}
			}
		}
		return q.SaveTraceDelivery(ctx, p)
	})
}

func (s *Store) ReleaseTrace(ctx context.Context, ref domain.TraceRunRef, ack bool) error {
	return s.changeDelivery(ctx, ref, domain.TraceExportResult{}, func(d *domain.TraceDelivery, c domain.TraceCollection, _ time.Time) error { return d.Release(c, ack) })
}

func (s *Store) ClaimTrace(ctx context.Context, ref domain.TraceRunRef, token string, wait, lease time.Duration) (bool, error) {
	claimed := false
	err := s.changeDelivery(ctx, ref, domain.TraceExportResult{}, func(d *domain.TraceDelivery, c domain.TraceCollection, now time.Time) error {
		claimed = d.Claim(c, token, now, wait, lease)
		// A failed claim can expire a lease or fail an incomplete collection.
		return nil
	})
	return claimed && err == nil, err
}

func (s *Store) FinishTrace(ctx context.Context, ref domain.TraceRunRef, token string, result domain.TraceExportResult, maxAttempts int) error {
	return s.changeDelivery(ctx, ref, result, func(d *domain.TraceDelivery, _ domain.TraceCollection, now time.Time) error {
		d.Finish(token, result, now, maxAttempts)
		return nil
	})
}

func (s *Store) RenewTrace(ctx context.Context, ref domain.TraceRunRef, token string) (bool, error) {
	rows, err := sqlc.New(s.Pool).RenewTraceDelivery(ctx, sqlc.RenewTraceDeliveryParams{Run: ref.ID, Tenant: ref.Tenant, App: ref.App, Token: token, At: traceTime(time.Now())})
	return rows == 1, err
}

func (s *Store) PendingTraces(ctx context.Context, wait, lease time.Duration, reconcile bool) ([]domain.TraceRunRef, error) {
	now := time.Now()
	rows, err := sqlc.New(s.Pool).PendingTraceDeliveries(ctx, sqlc.PendingTraceDeliveriesParams{Reconcile: reconcile, At: traceTime(now), Timeout: traceTime(now.Add(-wait)), Expired: traceTime(now.Add(-lease))})
	if err != nil {
		return nil, err
	}
	refs := make([]domain.TraceRunRef, 0, len(rows))
	for _, r := range rows {
		refs = append(refs, domain.TraceRunRef{Tenant: r.Tenant, App: r.App, ID: r.Run})
	}
	return refs, nil
}

func (s *Store) PurgeTraces(ctx context.Context, cutoff time.Time) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		ids, err := q.ExpiredTraceDeliveries(ctx, traceTime(cutoff))
		if err != nil || len(ids) == 0 {
			return err
		}
		if err = q.PurgeTraceBatches(ctx, ids); err != nil {
			return err
		}
		if err = q.PurgeTraceInvocations(ctx, ids); err != nil {
			return err
		}
		return q.PurgeTraceRuns(ctx, ids)
	})
}

// Read one complete capture in a single snapshot. Release the connection
// before opening the vault or contacting a provider.
func (s *Store) ClaimedTrace(ctx context.Context, ref domain.TraceRunRef, token string) (domain.TraceEnvelope, error) {
	var e domain.TraceEnvelope
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, s.Pool, opts, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.ClaimedTrace(ctx, sqlc.ClaimedTraceParams{Run: ref.ID, Tenant: ref.Tenant, App: ref.App, Token: token})
		if err != nil {
			return missing(err, domain.ErrTraceRunMissing)
		}
		invs, err := q.TraceInvocations(ctx, ref.ID)
		if err != nil {
			return err
		}
		batches, err := q.TraceBatches(ctx, ref.ID)
		if err != nil {
			return err
		}
		e = domain.TraceEnvelope{
			Ref: ref, Provider: row.Provider, Config: row.ProviderConfig, TraceID: row.TraceID,
			SourceID: row.Source, Session: row.SessionID, Content: row.CaptureContent, Outer: row.OuterTrace,
		}
		for _, v := range invs {
			e.Invocations = append(e.Invocations, domain.TraceInvocation{
				ID: v.Invocation, Agent: v.Agent, Parent: v.ParentSpanID, Span: v.SpanID,
				Node: v.Node, Call: v.AgentCall, Attempt: v.Attempt, Final: v.Finalized,
			})
		}
		for _, b := range batches {
			e.Batches = append(e.Batches, domain.TraceBatch{Invocation: b.Invocation, Spans: b.Spans})
		}
		return nil
	})
	if err != nil {
		return domain.TraceEnvelope{}, err
	}
	return e, nil
}
