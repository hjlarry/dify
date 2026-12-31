package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func lockTemporarySource(ctx context.Context, q *sqlc.Queries, p domain.CallParent) error {
	var err error
	switch {
	case p.Surface == "agent_app":
		_, err = q.LockTemporaryConversation(ctx, sqlc.LockTemporaryConversationParams{Tenant: p.Tenant, App: p.App, Conversation: p.Conversation})
	case p.WorkflowRun == "":
		_, err = q.LockTemporaryDebugApp(ctx, sqlc.LockTemporaryDebugAppParams{Tenant: p.Tenant, App: p.App})
		// A full run was locked and verified by lockAgentCall.
	}
	return noRow(err, domain.CallError("temporary_source_unavailable"))
}

func temporaryCaller(ctx context.Context, q *sqlc.Queries, d domain.CallPermit, scope domain.AgentScope) (sqlc.WorkflowAgentCallerRow, error) {
	var caller sqlc.WorkflowAgentCallerRow
	c, err := lockAgentCall(ctx, q, d.Parent, d.ID)
	if err != nil {
		return caller, err
	}
	w, err := c.work()
	if err != nil {
		return caller, err
	}
	if d.Token == "" || w.Token != d.Token || w.Record.Target.Kind != "temporary" || !w.SubmissionAllowed(time.Now()) {
		return caller, domain.ErrCallInactive
	}
	plan, err := originalCallPlan(ctx, q, w.Parent, w.Record.Snapshot)
	if err != nil {
		return caller, err
	}
	if plan.Kind != "snapshot" || scope != w.TemporaryScope(plan.Snapshot) {
		return caller, domain.ErrCallCapture
	}
	if err = lockTemporarySource(ctx, q, w.Parent); err != nil {
		return caller, err
	}
	caller.AgentID, caller.SnapshotID = w.Parent.Agent, plan.Snapshot
	return caller, nil
}

func (s Runs) CheckTemporarySource(ctx context.Context, d domain.CallPermit) error {
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		w, err := c.work()
		if err != nil {
			return err
		}
		if w.Record.Target.Kind != "temporary" || !w.SubmissionAllowed(time.Now()) {
			return domain.ErrCallInactive
		}
		return lockTemporarySource(ctx, q, c.parent)
	})
}

// Temporary continuations have a workspace but no app conversation, message
// or activity log. Fence the terminal receipt on the context generation.
func (s Runs) CheckpointTemporary(ctx context.Context, d domain.CallPermit, event domain.AgentEvent) error {
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		w, err := c.checkpointWork(event)
		if err != nil {
			return err
		}
		if w.Record.Target.Kind != "temporary" {
			return domain.ErrCallOperation
		}
		if !c.ownsContext() {
			return nil
		}
		if c.slot.LastCheckpointCallID.String() == w.ID {
			if optionalValue(c.slot.NativeCheckpointFingerprint) != event.Fingerprint {
				return domain.ErrCallCheckpoint
			}
			return nil
		}
		p := c.parent
		plan, err := originalCallPlan(ctx, q, p, w.Record.Snapshot)
		if err != nil {
			return err
		}
		participant, err := q.LockTemporaryParticipant(ctx, sqlc.LockTemporaryParticipantParams{Tenant: p.Tenant, App: p.App,
			ContextID: w.Record.Context, Agent: p.Agent, Snapshot: plan.Snapshot})
		if err != nil && (!p.Closed || !errors.Is(err, pgx.ErrNoRows)) {
			return noRow(err, domain.ErrCallCheckpoint)
		}
		if snapshot := event.Data["session_snapshot"]; snapshot != nil && participant != "" {
			if err := saveChildBinding(ctx, q, p.Tenant, p.App, participant, snapshot); err != nil {
				return err
			}
		}
		return expectOne(q.MarkTemporaryCheckpoint(ctx, sqlc.MarkTemporaryCheckpointParams{Tenant: p.Tenant, ContextID: w.Record.Context,
			CallID: w.ID, Fingerprint: &event.Fingerprint, Generation: c.slot.Generation}))
	})
}
