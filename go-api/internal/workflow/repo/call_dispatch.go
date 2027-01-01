package repo

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (c lockedCall) work() (domain.CallWork, error) {
	record, err := c.record()
	if err != nil {
		return domain.CallWork{}, err
	}
	if !c.row.TerminalAt.Valid && (!c.ownsContext() || c.row.Status != "queued" && optionalValue(c.slot.SnapshotID) != record.Snapshot) {
		return domain.CallWork{}, domain.ErrCallClaim
	}
	return domain.CallWork{CallPermit: domain.CallPermit{Parent: c.parent, ID: record.ID, Token: c.row.DispatchToken.String()},
		Record: record, Generation: optionalValue(c.row.ContextGeneration), Lease: c.row.DispatchLeaseUntil.Time, Inactive: !c.parentActive(time.Now())}, nil
}

func (c lockedCall) requireJob(ctx context.Context, q *sqlc.Queries) error {
	if c.row.TerminalAt.Valid {
		return nil
	}
	owned, err := q.OwnsAgentCallJob(ctx, sqlc.OwnsAgentCallJobParams{Tenant: c.parent.Tenant, CallID: c.row.ID.String()})
	if err == nil && !owned {
		return domain.ErrCallUnavailable
	}
	return err
}

// InspectCall resolves the actor from the durable queue. Expired requests
// settle without contacting any policy or backend service.
func (s Runs) InspectCall(ctx context.Context, id string) (domain.CallWork, error) {
	var w domain.CallWork
	if !domain.CallUUID(id) {
		return w, domain.ErrCallUUID
	}
	row, err := sqlc.New(s.Pool).AgentWorkOwner(ctx, id)
	if err != nil {
		return w, noRow(err, domain.ErrCallUnavailable)
	}
	p, err := callParent(row)
	if err != nil {
		return w, err
	}
	err = s.withCall(ctx, p, id, func(q *sqlc.Queries, c lockedCall) error {
		if err := c.requireJob(ctx, q); err != nil {
			return err
		}
		if c.row.Status == "queued" {
			now := time.Now()
			if !c.parentActive(now) || c.row.StopRequestedAt.Valid {
				return c.notExecuted(ctx, q, "parent_not_active")
			}
			if !now.Before(c.deadline()) {
				if !c.row.WaitEndedAt.Valid {
					if err := expectOne(q.EndExpiredCallWait(ctx, sqlc.EndExpiredCallWaitParams{Tenant: p.Tenant, CallID: id})); err != nil {
						return err
					}
				}
				return c.notExecuted(ctx, q, "deadline_exceeded")
			}
		}
		w, err = c.work()
		return err
	})
	if err != nil {
		return domain.CallWork{}, err
	}
	return w, nil
}

func (c lockedCall) refusal(w domain.CallWork, d domain.CallDecision, workspace bool, now time.Time) string {
	switch {
	case !c.parentActive(now):
		return "parent_not_active"
	case !workspace:
		return "workspace_unavailable"
	case !now.Before(c.deadline()):
		return "deadline_exceeded"
	case c.row.StopRequestedAt.Valid:
		return "stop_requested"
	case d.Denied != "":
		return string(d.Denied)
	case !domain.CallUUID(d.Snapshot) || w.Pin() != "" && w.Pin() != d.Snapshot || w.Record.Target.Kind == "temporary" && w.Pin() == "" ||
		optionalValue(c.row.SnapshotID) != optionalValue(c.slot.SnapshotID):
		return "snapshot_unavailable"
	case w.Record.Target.Kind == "temporary" && (!c.parent.Config.Temporary || c.parent.Config.Capture == nil):
		return "temporary_configuration_unavailable"
	}
	return ""
}

func (c lockedCall) capacity(ctx context.Context, q *sqlc.Queries, d domain.CallDecision) (string, bool, error) {
	p := c.parent
	slots, err := q.AgentCallCapacity(ctx, sqlc.AgentCallCapacityParams{Tenant: p.Tenant, Kind: c.row.TargetKind, Root: p.Root, Owner: p.Call, QueuedAt: c.row.CreatedAt, CallID: c.row.ID.String()})
	if err != nil {
		return "", false, err
	}
	if available := int64(d.Slots) - slots.Occupied; available > 0 {
		return "", slots.Earlier < available, nil
	}
	// One direct descendant can use its waiting parent's occupied slot.
	return p.Call, d.Slots > 0 && p.Call != "" && slots.OwnerActive == 1 && slots.Borrowers == 0, nil
}

// ClaimCall rechecks the exact policy inputs inside the workspace mutex.
// A lost race or busy workspace returns no permit, never a second create.
func (s Runs) ClaimCall(ctx context.Context, w domain.CallWork, d domain.CallDecision) (domain.CallWork, error) {
	var claimed domain.CallWork
	if w.ID == "" || w.Token != "" || w.Record.Status != "queued" || d.Lease < time.Millisecond || d.Retry < time.Millisecond || d.Slots < 0 ||
		d.Denied != "" && !domain.CallText(string(d.Denied), 96) {
		return claimed, domain.ErrCallOperation
	}
	p := w.Parent
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.LockCallWorkspace(ctx, p.Tenant)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		active := err == nil
		c, err := lockAgentCall(ctx, q, p, w.ID)
		if err != nil {
			return err
		}
		if c.row.Status != "queued" {
			return nil
		}
		if err := c.requireJob(ctx, q); err != nil {
			return err
		}
		if !c.ownsContext() {
			return domain.ErrCallClaim
		}
		current, err := c.record()
		if err != nil {
			return err
		}
		if current.Target != w.Record.Target || current.CallReceipt != w.Record.CallReceipt || current.Previous != w.Record.Previous ||
			current.Snapshot != w.Record.Snapshot || w.Generation != c.slot.Generation || !slices.Equal(current.Materials, w.Record.Materials) {
			return domain.CallError("queued_call_changed")
		}
		if reason := c.refusal(w, d, active, time.Now()); reason != "" {
			return c.notExecuted(ctx, q, reason)
		}
		owner, ok, err := c.capacity(ctx, q, d)
		if err != nil {
			return err
		}
		if !ok {
			return expectOne(q.DeferAgentCall(ctx, sqlc.DeferAgentCallParams{Tenant: p.Tenant, CallID: w.ID, DelayMs: d.Retry.Milliseconds()}))
		}
		token, err := uuid.NewV7()
		if err != nil {
			return err
		}
		if err = expectOne(q.PinAgentCallContext(ctx, sqlc.PinAgentCallContextParams{Tenant: p.Tenant, ContextID: current.Context, CallID: w.ID, Generation: w.Generation, Pin: d.Snapshot})); err != nil {
			return err
		}
		c.row, err = q.DispatchAgentCall(ctx, sqlc.DispatchAgentCallParams{Tenant: p.Tenant, Launch: p.ID, CallID: w.ID, Owner: owner, Pin: d.Snapshot, Token: token.String(), LeaseMs: d.Lease.Milliseconds()})
		if err != nil {
			return noRow(err, domain.ErrCallDispatch)
		}
		c.slot.SnapshotID = c.row.SnapshotID
		claimed, err = c.work()
		return err
	})
	if err != nil {
		return domain.CallWork{}, err
	}
	return claimed, nil
}

func (s Runs) ReadDispatch(ctx context.Context, d domain.CallPermit) (domain.CallWork, error) {
	var w domain.CallWork
	err := s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		var err error
		w, err = c.work()
		if err != nil {
			return err
		}
		if w.Record.Snapshot == "" || w.Record.Execution == "" && !w.SubmissionAllowed(time.Now()) {
			return domain.ErrCallInactive
		}
		return nil
	})
	if err != nil {
		return domain.CallWork{}, err
	}
	return w, nil
}
