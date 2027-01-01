package repo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) withDispatch(ctx context.Context, d domain.CallPermit, fn func(*sqlc.Queries, lockedCall) error) error {
	return s.withCall(ctx, d.Parent, d.ID, func(q *sqlc.Queries, c lockedCall) error {
		if !c.row.DispatchToken.Valid || c.row.DispatchToken.String() != d.Token {
			return domain.ErrCallDispatch
		}
		if !c.row.TerminalAt.Valid && !c.ownsContext() {
			return domain.ErrCallClaim
		}
		return fn(q, c)
	})
}

func (s Runs) StartCall(ctx context.Context, d domain.CallPermit, execution string) error {
	native, err := uuid.Parse(execution)
	if err != nil || !domain.CallText(execution, 255) {
		return domain.ErrCallUUID
	}
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		if c.row.ExecutionRef != nil && *c.row.ExecutionRef != execution {
			return domain.ErrExecutionChanged
		}
		if c.row.Status == "not_executed" {
			return domain.CallError("dispatch_not_active")
		}
		if err := expectOne(q.BindChildExecution(ctx, sqlc.BindChildExecutionParams{Tenant: d.Parent.Tenant, CallID: d.ID, Token: d.Token, Execution: execution})); err != nil {
			return err
		}
		if c.row.ExecutionRef == nil {
			if err := q.WakeAgentCallJob(ctx, sqlc.WakeAgentCallJobParams{Tenant: d.Parent.Tenant, CallID: d.ID}); err != nil {
				return err
			}
		}
		// A nested parent may already have bound via its first callback.
		// Submission recovery must agree with that exact native execution.
		nested, err := q.LockAgentParent(ctx, d.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if nested.ParentCallID.String() != d.ID || nested.RootRunID.String() != d.Parent.Root || nested.TenantID.String() != d.Parent.Tenant ||
			nested.PrincipalID.String() != d.Parent.User || nested.PrincipalKind != d.Parent.StoredRole() ||
			nested.ParentAgentID != c.row.TargetID || nested.ConversationID != c.row.ContextID {
			return domain.ErrCallUnavailable
		}
		_, err = q.BindAgentCallRun(ctx, sqlc.BindAgentCallRunParams{Launch: d.ID, Native: native.String()})
		return noRow(err, domain.ErrExecutionChanged)
	})
}

func (s Runs) RejectCall(ctx context.Context, d domain.CallPermit, reason string) error {
	if !domain.CallText(reason, 96) {
		return domain.ErrCallText
	}
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		if c.row.Status == "not_executed" && optionalValue(c.row.TerminalReason) == reason {
			return nil
		}
		if c.row.Status != "dispatching" || c.row.ExecutionRef != nil || c.row.TerminalAt.Valid {
			return domain.ErrDispatchStarted
		}
		return c.notExecuted(ctx, q, reason)
	})
}

func (s Runs) UncertainCall(ctx context.Context, d domain.CallPermit, reason string, submissionOnly bool) error {
	if !domain.CallText(reason, 96) {
		return domain.ErrCallText
	}
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		if c.row.TerminalAt.Valid || submissionOnly && c.row.ExecutionRef != nil {
			return nil
		}
		return expectOne(q.RecordCallUncertainty(ctx, sqlc.RecordCallUncertaintyParams{Tenant: d.Parent.Tenant, CallID: d.ID, Token: d.Token, Reason: reason}))
	})
}

func (s Runs) RecordCallCancellation(ctx context.Context, d domain.CallPermit) error {
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		if c.row.ExecutionRef == nil || !c.row.StopRequestedAt.Valid {
			return domain.CallError("stop_dispatch_not_active")
		}
		return expectOne(q.RecordCallCancelReceipt(ctx, sqlc.RecordCallCancelReceiptParams{Tenant: d.Parent.Tenant, CallID: d.ID, Token: d.Token}))
	})
}

func (s Runs) FinishCall(ctx context.Context, d domain.CallPermit, t domain.CallTerminal) error {
	switch t.Status {
	case "succeeded", "failed", "stopped":
	default:
		return domain.CallError("invalid_terminal_status")
	}
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		return c.terminal(ctx, q, t)
	})
}

func (c lockedCall) notExecuted(ctx context.Context, q *sqlc.Queries, reason string) error {
	return c.terminal(ctx, q, domain.CallTerminal{Key: "not-executed", Status: "not_executed", Reason: reason})
}

// The fingerprint records what the runner sent, even if output validation
// changes the stored status. A late replay never releases the next owner.
func (c lockedCall) terminal(ctx context.Context, q *sqlc.Queries, t domain.CallTerminal) error {
	fp, err := t.Fingerprint()
	if err != nil {
		return err
	}
	r := c.row
	if r.TerminalAt.Valid {
		if optionalValue(r.TerminalKey) == t.Key && optionalValue(r.TerminalFingerprint) == fp {
			return nil
		}
		return domain.ErrTerminalChanged
	}
	if !c.ownsContext() {
		return domain.ErrCallClaim
	}
	v := sqlc.FinishAgentCallParams{Tenant: c.parent.Tenant, CallID: r.ID.String(), Token: r.DispatchToken.String(),
		TerminalKey: t.Key, Status: t.Status, Reason: t.Reason, Fingerprint: fp}
	if t.Status != "not_executed" {
		v.LastState = cmp.Or(t.State, t.Status)
		v.Result, err = json.Marshal(t.Output)
		if err != nil {
			return domain.ErrCallJSON
		}
		v.LogOutput, err = json.Marshal(domain.CallLogValue(t.Output))
		if err != nil {
			return domain.ErrCallJSON
		}
		if t.Status == "succeeded" && !t.Matches(optionalValue(r.OutputFormat)) {
			v.Status, v.Reason = "failed", "output_format_invalid"
		}
		if t.Status == "stopped" {
			v.Confirmation = cmp.Or(t.Source, "runner_terminal")
		}
	}
	if err = expectOne(q.FinishAgentCall(ctx, v)); err != nil {
		return err
	}
	if err = q.DropAgentCallJob(ctx, sqlc.DropAgentCallJobParams{Tenant: c.parent.Tenant, CallID: v.CallID}); err != nil {
		return err
	}
	return expectOne(q.ReleaseAgentCallContext(ctx, sqlc.ReleaseAgentCallContextParams{Tenant: c.parent.Tenant, ContextID: r.ContextID.String(), CallID: v.CallID, Generation: c.slot.Generation}))
}
