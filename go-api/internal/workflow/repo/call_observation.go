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

// Persist a correlated provider observation and its progress or question
// under the original Call permit. Replaying a poll reuses the message keys.
func (s Runs) RecordExternalCall(ctx context.Context, d domain.CallPermit, e domain.ExternalCallEvent) error {
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		if c.row.TargetKind != "external" || optionalValue(c.row.ExecutionRef) != d.ID {
			return domain.ErrCallUnavailable
		}
		if !c.feedable(time.Now()) {
			return nil
		}
		for _, post := range e.Posts {
			if post.Kind != "progress" && post.Kind != "needs_input" {
				return domain.ErrCallOperation
			}
			if _, err := c.appendPost(ctx, q, post, nil); err != nil {
				return err
			}
		}
		return expectOne(q.RecordExternalCallState(ctx, sqlc.RecordExternalCallStateParams{Tenant: c.parent.Tenant, CallID: d.ID, Token: d.Token, RemoteState: e.State, Blocked: e.Blocked}))
	})
}
