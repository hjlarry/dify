package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func optionalValue[T any](p *T) (v T) {
	if p != nil {
		return *p
	}
	return
}

type lockedCall struct {
	parent     domain.CallParent
	row        sqlc.AgentCall
	slot       sqlc.AgentCallContext
	rootActive bool
}

func lockAgentCall(ctx context.Context, q *sqlc.Queries, p domain.CallParent, id string) (lockedCall, error) {
	var c lockedCall
	if !domain.CallUUID(id) {
		return c, domain.ErrCallUUID
	}
	// The workflow row precedes the parent, call and context everywhere.
	err := lockCallWorkflow(ctx, q, p)
	if err != nil && !errors.Is(err, domain.ErrCallInactive) {
		return c, err
	}
	c.rootActive = err == nil
	c.parent, err = lockCallOwner(ctx, q, p)
	if err != nil {
		return c, err
	}
	c.row, err = q.LockAgentCall(ctx, sqlc.LockAgentCallParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID, CallID: id})
	if err != nil {
		return c, noRow(err, domain.ErrCallUnavailable)
	}
	if !c.row.ContextID.Valid {
		return c, domain.ErrCallClaim
	}
	c.slot, err = q.LockAgentCallContext(ctx, sqlc.LockAgentCallContextParams{Tenant: p.Tenant, ContextID: c.row.ContextID.String()})
	if err != nil {
		return c, noRow(err, domain.ErrCallClaim)
	}
	x := c.slot
	if x.AppID.String() != p.App || x.ParentAgentID.String() != p.Agent || x.PrincipalID.String() != p.User || x.PrincipalKind != p.StoredRole() || x.Surface != p.Surface ||
		x.WorkflowRunID.String() != p.WorkflowRun || x.ParentNodeExecutionID.String() != p.Execution || x.ConversationID.String() != p.Conversation ||
		x.TargetKind != c.row.TargetKind || x.TargetID != c.row.TargetID {
		return c, domain.ErrCallClaim
	}
	return c, nil
}

func (c lockedCall) ownsContext() bool {
	return c.row.ContextGeneration != nil && c.slot.ActiveCallID == c.row.ID && c.slot.Generation == *c.row.ContextGeneration
}

func (c lockedCall) deadline() time.Time {
	if t := c.row.DeadlineAt; t.Valid && t.Time.Before(c.parent.Deadline) {
		return t.Time
	}
	return c.parent.Deadline
}

func (c lockedCall) parentActive(now time.Time) bool {
	return c.rootActive && !c.parent.Closed && !c.parent.Sealed && now.Before(c.parent.Deadline)
}

func (c lockedCall) feedable(now time.Time) bool {
	r := c.row
	live := r.Status == "queued" || r.Status == "dispatching" || r.Status == "running" || r.Status == "outcome_unknown" && r.ExecutionRef != nil && r.TargetKind != "external"
	return live && c.parentActive(now) && now.Before(c.deadline()) && !r.TerminalAt.Valid && !r.StopRequestedAt.Valid && c.ownsContext()
}

func (c lockedCall) record() (domain.CallRecord, error) {
	r := c.row
	v := domain.CallRecord{
		CallReceipt: domain.CallReceipt{ID: r.ID.String(), Context: r.ContextID.String()},
		Target:      domain.CallTarget{Kind: r.TargetKind, ID: r.TargetID.String()}, Status: r.Status, Previous: r.PreviousCallID.String(),
		Snapshot: optionalValue(r.SnapshotID), Execution: optionalValue(r.ExecutionRef), TaskName: optionalValue(r.TaskName), Format: optionalValue(r.OutputFormat),
		Input: r.InputData, Output: r.OutputData, Deadline: c.deadline(), Terminal: r.TerminalAt.Time, WaitEnded: r.WaitEndedAt.Time,
		StopRequested: r.StopRequestedAt.Time, StopConfirmed: r.StopConfirmedAt.Time, CancelDispatched: r.CancelDispatchedAt.Time,
		Reason: optionalValue(r.TerminalReason), WaitReason: optionalValue(r.WaitEndedReason), StopReason: optionalValue(r.StopRequestedReason),
		StopSource: optionalValue(r.StopConfirmedSource), LastState: optionalValue(r.LastExecutionState), Consumed: r.DeliveryConsumedAt.Valid, CanSupplement: c.feedable(time.Now()) && !r.InputClosedAt.Valid,
	}
	if json.Unmarshal(r.MaterialIds, &v.Materials) != nil {
		return domain.CallRecord{}, domain.ErrCallJSON
	}
	return v, nil
}

func (s Runs) withCall(ctx context.Context, p domain.CallParent, id string, fn func(*sqlc.Queries, lockedCall) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		c, err := lockAgentCall(ctx, q, p, id)
		if err != nil {
			return err
		}
		return fn(q, c)
	})
}

func (c lockedCall) authorizeChild(child domain.ChildIdentity) (string, error) {
	r := c.row
	if !child.Valid() || r.ID.String() != child.ID || r.DispatchToken.String() != child.Token {
		return "", domain.ErrCallUnavailable
	}
	if r.ExecutionRef == nil {
		if r.Status == "dispatching" || r.Status == "outcome_unknown" {
			return "pending", nil
		}
		return "closed", nil
	}
	run, err := uuid.Parse(*r.ExecutionRef)
	if err != nil || run.String() != child.Run {
		return "", domain.ErrCallUnavailable
	}
	return "", nil
}
