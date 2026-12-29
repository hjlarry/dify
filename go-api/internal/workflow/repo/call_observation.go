package repo

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) DueCalls(ctx context.Context, lease time.Duration) ([]string, error) {
	if lease < time.Millisecond {
		return nil, domain.ErrCallOperation
	}
	return sqlc.New(s.Pool).DueAgentCalls(ctx, lease.Milliseconds())
}

// A missing create receipt permits only an idempotency-key lookup. No
// recovery path may clear dispatch_token or move a dispatch back to queued.
func (s Runs) ReserveCallLookup(ctx context.Context, d domain.CallPermit, lease, retry time.Duration) (bool, error) {
	if lease < time.Millisecond || retry < time.Millisecond || !domain.CallUUID(d.Token) {
		return false, domain.ErrCallOperation
	}
	n, err := sqlc.New(s.Pool).ReserveCallLookup(ctx, sqlc.ReserveCallLookupParams{Tenant: d.Parent.Tenant, Launch: d.Parent.ID, CallID: d.ID, Token: d.Token, LeaseMs: lease.Milliseconds(), RetryMs: retry.Milliseconds()})
	return n == 1, err
}

func (s Runs) ObserveCall(ctx context.Context, d domain.CallPermit) (domain.CallObservation, error) {
	if !domain.CallUUID(d.Token) {
		return domain.CallObservation{}, domain.ErrCallDispatch
	}
	row, err := sqlc.New(s.Pool).ClaimCallObservation(ctx, sqlc.ClaimCallObservationParams{Tenant: d.Parent.Tenant, Launch: d.Parent.ID, CallID: d.ID, Token: d.Token})
	if err != nil {
		return domain.CallObservation{}, noRow(err, nil)
	}
	return domain.CallObservation{CallPermit: d, Observer: row.Observer, Cursor: row.Position, StopSent: row.StopSent}, nil
}

func (s Runs) AdvanceCall(ctx context.Context, o domain.CallObservation, cursor string, delay time.Duration) error {
	if !domain.CallText(cursor, 255) || delay < time.Millisecond || !domain.CallUUID(o.Observer) {
		return domain.ErrCallCursor
	}
	n, err := sqlc.New(s.Pool).AdvanceCallObservation(ctx, sqlc.AdvanceCallObservationParams{Tenant: o.Parent.Tenant, Launch: o.Parent.ID, CallID: o.ID, Token: o.Token, Observer: o.Observer, Position: cursor, DelayMs: delay.Milliseconds()})
	if err == nil && n != 1 {
		return domain.ErrCallDispatch
	}
	return err
}
