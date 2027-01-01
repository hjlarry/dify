package repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Register the transport wakeup and bind its execution in the same commit.
// A lost commit receipt is resolved by reading the Call, never by sending again.
func (s *Store) QueueExternalCall(ctx context.Context, w run.CallWork, v *domain.ExternalRun, rootApp string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		p, r := w.Parent, w.Record
		var owner string
		err := tx.QueryRow(ctx, `SELECT c.id::text FROM agent_calls c
 JOIN agent_call_parent_runs p ON p.id=c.parent_run_id AND p.tenant_id=c.tenant_id AND p.root_run_id=c.root_run_id
 JOIN agent_call_contexts x ON x.id=c.context_id AND x.tenant_id=c.tenant_id AND x.active_call_id=c.id AND x.generation=c.context_generation
 JOIN go_agent_call_jobs j ON j.tenant_id=c.tenant_id AND j.call_id=c.id
 WHERE c.tenant_id=$1 AND c.id=$2 AND c.dispatch_token=$3 AND c.parent_run_id=$4 AND c.target_kind='external'
 AND c.target_id=$5 AND c.snapshot_id=$6 AND c.context_id=$7 AND p.app_id=$8 AND p.principal_id=$9 AND p.principal_kind=$10
 AND c.status='dispatching' AND c.execution_ref IS NULL AND c.terminal_at IS NULL AND c.stop_requested_at IS NULL
 AND c.dispatch_lease_until>timezone('UTC',clock_timestamp()) AND p.closed_at IS NULL AND p.output_sealed_at IS NULL
 AND least(p.deadline_at,c.deadline_at)>timezone('UTC',clock_timestamp()) FOR UPDATE OF c`, p.Tenant, w.ID, w.Token, p.ID, r.Target.ID, r.Snapshot, r.Context, p.App, p.User, p.StoredRole()).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return run.ErrCallInactive
		}
		if err != nil {
			return err
		}
		if err = pinExternalAsset(ctx, tx, v); err != nil {
			if errors.Is(err, domain.ErrExternalConflict) || errors.Is(err, domain.ErrExternalTest) || errors.Is(err, domain.ErrAgentMissing) {
				return run.ErrPinUnavailable
			}
			return err
		}
		if r.Previous != "" {
			v.Carried, err = q.ExternalCallContinuation(ctx, sqlc.ExternalCallContinuationParams{Tenant: p.Tenant, Previous: r.Previous, ContextID: r.Context, Agent: r.Target.ID, Pin: r.Snapshot, Actor: p.User, App: p.App, ActorRole: p.StoredRole()})
			if errors.Is(err, pgx.ErrNoRows) {
				return run.CallError("external_context_unavailable")
			}
			if err != nil {
				return err
			}
		}
		// A connected Agent's own tracing switch cannot override the root
		// caller's consent. Older launches fall back to their root app policy.
		var collect, capture *bool
		err = tx.QueryRow(ctx, `SELECT bool_and(trace_capture_agent),bool_and(coalesce(trace_capture_content,false))
 FROM agent_call_parent_runs WHERE tenant_id=$1 AND root_run_id=$2
 AND (id=$3 OR (parent_call_id IS NULL AND app_id=$4)) AND trace_capture_agent IS NOT NULL`, p.Tenant, p.Root, p.ID, rootApp).Scan(&collect, &capture)
		if err != nil {
			return err
		}
		if collect == nil {
			policy, err := tracePolicy(ctx, q, domain.Scope{Tenant: p.Tenant, App: rootApp})
			if err != nil {
				return err
			}
			v.Tracing = policy.Enabled && policy.CaptureAgent
			v.Job["agent_call_trace_capture_content"] = v.Tracing && policy.CaptureContent
		} else {
			v.Tracing = *collect
			v.Job["agent_call_trace_capture_content"] = v.Tracing && capture != nil && *capture
		}
		if err = insertExternalRun(ctx, tx, v, v.Started); err != nil {
			return err
		}
		n, err := q.BindChildExecution(ctx, sqlc.BindChildExecutionParams{Tenant: p.Tenant, CallID: owner, Token: w.Token, Execution: v.ID})
		if err != nil {
			return err
		}
		if n != 1 {
			return run.ErrCallInactive
		}
		return q.WakeAgentCallJob(ctx, sqlc.WakeAgentCallJobParams{Tenant: p.Tenant, CallID: owner})
	})
}

func externalCallActive(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun) (bool, error) {
	var active bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM agent_calls c
 JOIN agent_call_parent_runs p ON p.tenant_id=c.tenant_id AND p.id=c.parent_run_id AND p.root_run_id=c.root_run_id
 JOIN go_agent_call_jobs j ON j.tenant_id=c.tenant_id AND j.call_id=c.id
 WHERE c.tenant_id=$1 AND c.id=$2 AND c.parent_run_id=$3 AND c.context_id=$4 AND c.target_kind='external'
 AND c.target_id=$5 AND c.snapshot_id=$6 AND c.execution_ref=c.id::text AND c.dispatch_token IS NOT NULL
 AND p.principal_id=$7 AND p.app_id=$8 AND p.principal_kind=$9 AND c.terminal_at IS NULL
 AND c.stop_requested_at IS NULL AND p.closed_at IS NULL AND p.output_sealed_at IS NULL
 AND least(c.deadline_at,p.deadline_at)>timezone('UTC',clock_timestamp()))`, v.Owner.Tenant, v.ID, v.Identity.ID, v.Identity.Frame, v.Agent, v.Revision, v.Owner.Actor, v.Owner.App, v.Owner.Role).Scan(&active)
	return active, err
}

// A provider task is owned by exactly one invocation on a verified revision.
// Serialize the first observation, including concurrent submissions with
// different local IDs which happen to receive the same remote task.
func checkExternalTask(ctx context.Context, tx pgx.Tx, c *domain.ExternalCommand) error {
	v := c.Run
	key := "external/task/" + v.Owner.Tenant + "/" + v.Agent + "/" + v.Revision + "/" + v.Task
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", key); err != nil {
		return err
	}
	var conflict bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM external_agent_invocations
 WHERE tenant_id=$1 AND agent_id=$2 AND connection_revision_id=$3 AND remote_task_id=$4 AND id<>$5)`,
		v.Owner.Tenant, v.Agent, v.Revision, v.Task, v.ID).Scan(&conflict)
	if err != nil || !conflict {
		return err
	}
	v.Submission, v.Remote, v.Task, v.Context, v.Outputs = "submission_unknown", "unknown", "", "", nil
	v.End(time.Now().UTC(), "failed", "task_correlation_failed", "The task already belongs to another invocation.")
	c.Next, c.Receipt, c.Observations, c.Retry = "", nil, nil, nil
	return nil
}

// A supplement is an explicit second business message, not a retry. Commit
// its sequence before network I/O and leave the durable command as a poll,
// so a lost receipt can only lead to a read of the known remote task.
func claimExternalSupplement(ctx context.Context, tx pgx.Tx, c *domain.ExternalCommand) error {
	v := c.Run
	if v.Owner.Origin != "agent_call" || c.Background || c.Kind != "poll" || v.Remote != "input_required" || v.Task == "" || v.Context == "" || v.Cancel != "none" || v.Job["agent_call_can_supplement"] != true {
		return nil
	}
	var value any
	var unavailable bool
	var sequence int32
	err := tx.QueryRow(ctx, `WITH question AS (
 SELECT sequence,message_key,payload FROM agent_call_messages WHERE tenant_id=$1 AND call_id=$2 AND kind='needs_input'
 ORDER BY sequence DESC LIMIT 1
 ), answer AS (
 SELECT m.sequence,m.payload,m.unavailable FROM agent_call_messages m
 JOIN question q ON q.message_key=$3 AND q.payload->>'kind'='input_required'
 JOIN agent_calls a ON a.tenant_id=m.tenant_id AND a.id=m.call_id
 WHERE m.tenant_id=$1 AND m.call_id=$2 AND m.kind='supplement'
 AND m.sequence>greatest(q.sequence,coalesce(a.external_supplement_sequence,0))
 AND (m.question_sequence IS NULL OR m.question_sequence=q.sequence)
 ORDER BY m.sequence LIMIT 1
 )
 UPDATE agent_calls c SET external_supplement_sequence=a.sequence FROM answer a
 WHERE c.tenant_id=$1 AND c.id=$2 AND c.target_kind='external' AND c.status='running'
 AND c.execution_ref=c.id::text AND c.dispatch_token IS NOT NULL AND c.terminal_at IS NULL AND c.stop_requested_at IS NULL
 AND coalesce(c.external_supplement_sequence,0)<a.sequence
 RETURNING a.sequence,a.payload,a.unavailable`, v.Owner.Tenant, v.ID, fmt.Sprintf("external-action:%d", v.CallActionVersion())).Scan(&sequence, &value, &unavailable)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	v.Job["agent_call_supplement_sequence"] = sequence
	text, err := domain.ExternalCallText(value)
	if err != nil || unavailable {
		v.Job["agent_call_can_supplement"] = false
		v.Job["agent_call_action_version"] = v.Version + 1
		if err = saveExternalRun(ctx, tx, v); err != nil {
			return err
		}
		// The call worker will deliver the unavailable action and stop this task.
		c.Kind = "wake"
		return nil
	}
	c.Supplement, c.SupplementSequence = text, sequence
	return saveExternalRun(ctx, tx, v)
}
