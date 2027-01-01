package repo

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func callReplay(ctx context.Context, q *sqlc.Queries, p domain.CallParent, a domain.CallAdmission) (domain.CallReceipt, error) {
	r, err := q.AgentCallReplay(ctx, sqlc.AgentCallReplayParams{Tenant: p.Tenant, App: p.App, Launch: p.ID, Actor: p.User, ActorRole: p.StoredRole(), Agent: p.Agent, Digest: a.Digest})
	if err != nil {
		return domain.CallReceipt{}, noRow(err, nil)
	}
	if a.Fingerprint != r.RequestFingerprint {
		return domain.CallReceipt{}, domain.ErrCallReplay
	}
	return domain.CallReceipt{ID: r.CallID, Context: r.ContextID}, nil
}

func callPredecessor(ctx context.Context, q *sqlc.Queries, p domain.CallParent, a domain.CallAdmission) (sqlc.LockCallPredecessorRow, error) {
	v, err := q.LockCallPredecessor(ctx, sqlc.LockCallPredecessorParams{Launch: p.ID, Tenant: p.Tenant, Previous: a.Previous, Kind: a.Target.Kind, Target: a.Target.ID})
	if err != nil {
		return v, noRow(err, domain.ErrCallUnavailable)
	}
	if !v.Finished {
		return v, domain.ErrCallUnfinished
	}
	if a.Target.Kind == "external" {
		if v.Busy {
			return v, domain.ErrCallBusy
		}
		if !v.CurrentGeneration {
			return v, domain.CallError("external_context_stale")
		}
		_, err := q.ExternalCallContinuation(ctx, sqlc.ExternalCallContinuationParams{Tenant: p.Tenant, Previous: a.Previous, ContextID: v.ContextID, Agent: a.Target.ID, Pin: v.Pin, Actor: p.User, App: p.App, ActorRole: p.StoredRole()})
		if err != nil {
			return v, noRow(err, domain.CallError("external_context_unavailable"))
		}
	}
	if !v.Pinned || v.Pin == "" {
		return v, domain.ErrCallPin
	}
	return v, nil
}

// Preflight performs no mutations or network calls. Exact replays retain
// their receipt after closure. New work must pass current policy checks.
func (s Runs) PreflightCall(ctx context.Context, p domain.CallParent, a domain.CallAdmission) (domain.CallReceipt, string, error) {
	q := sqlc.New(s.Pool)
	receipt, err := callReplay(ctx, q, p, a)
	if err != nil || receipt.ID != "" {
		return receipt, "", err
	}
	if p.Closed || p.Sealed || !p.Deadline.After(time.Now()) {
		return receipt, "", domain.ErrCallInactive
	}
	if a.Previous != "" {
		previous, err := callPredecessor(ctx, q, p, a)
		return receipt, previous.Pin, err
	}
	if a.Target.Kind == "temporary" {
		return receipt, p.ID, nil
	}
	return receipt, "", nil
}

func lockCallRoot(ctx context.Context, q *sqlc.Queries, p domain.CallParent) error {
	if _, err := q.LockCallWorkspace(ctx, p.Tenant); err != nil {
		return noRow(err, domain.ErrCallWorkspace)
	}
	return lockCallWorkflow(ctx, q, p)
}

func lockCallWorkflow(ctx context.Context, q *sqlc.Queries, p domain.CallParent) error {
	if p.WorkflowRun == "" && p.Call == "" {
		return nil
	}
	active, err := q.LockCallRootWorkflow(ctx, sqlc.LockCallRootWorkflowParams{Tenant: p.Tenant, Root: p.Root})
	if errors.Is(err, pgx.ErrNoRows) && p.WorkflowRun == "" {
		return nil
	}
	if err != nil {
		return noRow(err, domain.ErrCallInactive)
	}
	if !active {
		return domain.ErrCallInactive
	}
	return nil
}

func sameCallOwner(p, current domain.CallParent) bool {
	p.Closed, p.Sealed, p.Deadline = current.Closed, current.Sealed, current.Deadline
	return reflect.DeepEqual(p, current)
}

func lockCallOwner(ctx context.Context, q *sqlc.Queries, p domain.CallParent) (domain.CallParent, error) {
	current, err := lockParent(ctx, q, p.ID)
	if err != nil {
		return domain.CallParent{}, err
	}
	if !sameCallOwner(p, current) {
		return domain.CallParent{}, domain.ErrCallUnavailable
	}
	return current, nil
}

func claimContext(ctx context.Context, q *sqlc.Queries, p domain.CallParent, a domain.CallAdmission, pin, id string) (string, int32, string, error) {
	if a.Previous == "" {
		contextID, err := q.NewAgentCallContext(ctx, sqlc.NewAgentCallContextParams{Kind: a.Target.Kind, Target: a.Target.ID, CallID: id, Pin: pin, Launch: p.ID, Tenant: p.Tenant})
		return contextID, 1, a.TaskName, err
	}
	v, err := callPredecessor(ctx, q, p, a)
	if err != nil {
		return "", 0, "", err
	}
	if pin != v.Pin {
		return "", 0, "", domain.ErrCallPin
	}
	if v.Busy {
		return "", 0, "", domain.ErrCallBusy
	}
	gen, err := q.AdvanceAgentCallContext(ctx, sqlc.AdvanceAgentCallContextParams{CallID: id, ContextID: v.ContextID, Tenant: p.Tenant, Generation: v.Generation, Pin: pin})
	return v.ContextID, gen, v.TaskName, noRow(err, domain.ErrCallBusy)
}

// AdmitCall claims a continuation and records its new generation atomically.
// No remote policy or model operation may run while these locks are held.
func (s Runs) AdmitCall(ctx context.Context, p domain.CallParent, a domain.CallAdmission, pin string, timeout time.Duration) (domain.CallReceipt, error) {
	var receipt domain.CallReceipt
	if timeout < time.Millisecond || !p.Valid() || len(a.Digest) != 64 || len(a.Fingerprint) != 64 {
		return receipt, domain.ErrCallOperation
	}
	input, err := json.Marshal(a.Input)
	if err != nil {
		return receipt, domain.ErrCallJSON
	}
	logged, err := json.Marshal(domain.CallLogValue(a.Input))
	if err != nil {
		return receipt, domain.ErrCallJSON
	}
	materials, err := json.Marshal(a.Materials)
	if err != nil {
		return receipt, domain.ErrCallJSON
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lockCallRoot(ctx, q, p); err != nil {
			return err
		}
		owner, err := lockCallOwner(ctx, q, p)
		if err != nil {
			return err
		}
		receipt, err = callReplay(ctx, q, p, a)
		if err != nil || receipt.ID != "" {
			return err
		}
		if owner.Closed || owner.Sealed || !owner.Deadline.After(time.Now()) {
			return domain.ErrCallInactive
		}
		count, err := q.AgentCallRootCount(ctx, sqlc.AgentCallRootCountParams{Tenant: p.Tenant, Root: p.Root})
		if err != nil {
			return err
		}
		if count >= 128 {
			return domain.ErrCallLimit
		}
		switch a.Target.Kind {
		case "dify", "external":
			if !slices.Contains(p.Config.Targets, a.Target) || p.Agent == a.Target.ID {
				return domain.ErrTargetForbidden
			}
			if a.Previous == "" {
				pin = ""
			}
		case "temporary":
			if !p.Config.Temporary {
				return domain.ErrCallTemporary
			}
			if p.Config.Capture == nil || pin == "" || a.Previous == "" && pin != p.ID {
				return domain.ErrCallCapture
			}
		default:
			return domain.ErrTargetForbidden
		}
		call, err := uuid.NewV7()
		if err != nil {
			return err
		}
		contextID, generation, task, err := claimContext(ctx, q, p, a, pin, call.String())
		if err != nil {
			return err
		}
		id, err := q.EnqueueAgentCall(ctx, sqlc.EnqueueAgentCallParams{CallID: call.String(), ContextID: contextID, Generation: generation, Previous: a.Previous, TaskName: task, Kind: a.Target.Kind, Target: a.Target.ID, Pin: pin,
			Digest: a.Digest, Fingerprint: a.Fingerprint, InputData: input, LogInput: logged, Materials: materials, Format: a.Format, TimeoutMs: timeout.Milliseconds(), Launch: p.ID, Tenant: p.Tenant})
		if err != nil {
			return noRow(err, domain.ErrCallInactive)
		}
		receipt = domain.CallReceipt{ID: id, Context: contextID}
		return nil
	})
	if err != nil {
		return domain.CallReceipt{}, err
	}
	return receipt, nil
}
