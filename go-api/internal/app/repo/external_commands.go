package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (s *Store) CancelExternal(ctx context.Context, sc domain.Scope, id, origin, trigger string, seconds int) error {
	if uuid.Validate(id) != nil {
		return domain.ErrAgentMissing
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var v domain.ExternalRun
		var expired bool
		err := tx.QueryRow(ctx, `SELECT i.runtime_snapshot,i.deleted_at IS NOT NULL OR coalesce(i.test_expires_at<=now(),false)
   FROM external_agent_invocations i WHERE `+externalOwned+` FOR UPDATE`, sc.Tenant, sc.Agent, sc.Account, id, origin, sc.App).Scan(&v, &expired)
		if err != nil {
			return externalNotFound(err)
		}
		if expired {
			return domain.ErrExternalGone
		}
		if v.State != "waiting" && v.State != "retry_pending" {
			return nil
		}
		now := time.Now().UTC()
		if v.Task == "" || v.State == "retry_pending" {
			v.End(now, "stopped", "execution_stopped", "Execution was stopped.")
			if v.Submission == "prepared" {
				v.Submission = "rejected"
			} else if v.Submission == "send_started" {
				v.Submission = "submission_unknown"
			}
			_, err = tx.Exec(ctx, `UPDATE external_agent_commands SET state='done' WHERE tenant_id=$1 AND invocation_id=$2 AND state='go_ready'`, sc.Tenant, id)
			if err != nil {
				return err
			}
		} else {
			v.CancelTrigger = trigger
			if v.Cancel != "requested" {
				deadline := now.Add(time.Duration(seconds) * time.Second)
				if v.Logical.Before(deadline) {
					deadline = v.Logical
				}
				v.Cancel, v.CancelUntil = "requested", &deadline
				// Wake a Go poll, or leave a classic cancellation on the original
				// owner's queue. An in-flight poll sees the request at its commit fence.
				var owned bool
				err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM external_agent_commands WHERE tenant_id=$1 AND invocation_id=$2 AND state IN ('go_ready','go_leased'))`, sc.Tenant, id).Scan(&owned)
				if err != nil {
					return err
				}
				if owned {
					_, err = tx.Exec(ctx, `UPDATE external_agent_commands SET kind='cancel',next_run_at=now()
       WHERE tenant_id=$1 AND invocation_id=$2 AND state='go_ready'`, sc.Tenant, id)
				} else {
					_, err = tx.Exec(ctx, `INSERT INTO external_agent_commands
     (id,tenant_id,invocation_id,command_key,kind,next_run_at,state,fence,attempts,background,payload,created_at)
     VALUES(public.uuidv7(),$1,$2,$3,'cancel',now(),'ready',0,0,false,'{}',now()) ON CONFLICT DO NOTHING`, sc.Tenant, id, id+":cancel:user")
				}
				if err != nil {
					return err
				}
			}
		}
		return saveExternalRun(ctx, tx, &v)
	})
}

// Commit the Send fence before network I/O. Expiration of a Send lease is
// ambiguous: only a known remote task may be queried after a crash.
func (s *Store) ClaimExternal(ctx context.Context, now time.Time, lease time.Duration, standalone bool, limits domain.ExternalCapacity) (*domain.ExternalCommand, error) {
	var command *domain.ExternalCommand
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		v := new(domain.ExternalRun)
		c := &domain.ExternalCommand{Run: v, Lease: uuid.NewString()}
		var state string
		var version int
		var deleted bool
		err := tx.QueryRow(ctx, `SELECT c.id::text,c.kind,c.state,c.background,i.runtime_snapshot,i.version,i.deleted_at IS NOT NULL
   FROM external_agent_commands c JOIN external_agent_invocations i ON i.tenant_id=c.tenant_id AND i.id=c.invocation_id
   WHERE ((c.state='go_ready' OR ($2 AND c.state='ready')) AND c.next_run_at<=$1
   OR (c.state='go_leased' OR ($2 AND c.state='leased')) AND c.lease_until<=$1)
   ORDER BY c.background,c.next_run_at,c.id LIMIT 1 FOR UPDATE OF i,c SKIP LOCKED`, now, standalone).Scan(&c.ID, &c.Kind, &state, &c.Background, v, &version, &deleted)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		v.Version = version
		if deleted || v.Deleted || v.State != "waiting" && !c.Background && c.Kind != "retry" {
			_, err = tx.Exec(ctx, "UPDATE external_agent_commands SET state='done',lease_token=NULL,lease_until=NULL WHERE id=$1 AND tenant_id=$2", c.ID, v.Owner.Tenant)
			return err
		}
		if !c.Background && (v.Identity.WorkflowRun != "" || v.Owner.Origin == "agent_call") {
			check := externalWorkflowActive
			if v.Owner.Origin == "agent_call" {
				check = externalCallActive
			}
			active, err := check(ctx, tx, v)
			if err != nil {
				return err
			}
			if !active {
				if v.Task == "" || c.Kind == "retry" {
					if v.Submission == "prepared" {
						v.Submission = "rejected"
					} else if v.Submission == "send_started" {
						v.Submission = "submission_unknown"
					}
					v.End(now, "stopped", "execution_stopped", "Workflow execution stopped.")
					if err := saveExternalRun(ctx, tx, v); err != nil {
						return err
					}
					_, err = tx.Exec(ctx, "UPDATE external_agent_commands SET state='done',lease_token=NULL,lease_until=NULL WHERE id=$1 AND tenant_id=$2", c.ID, v.Owner.Tenant)
					return err
				}
				if v.Cancel != "requested" {
					until := now.Add(time.Duration(limits.CancelWindow) * time.Second)
					v.Cancel, v.CancelTrigger, v.CancelUntil = "requested", "workflow_stop", &until
					c.Kind = "cancel"
				}
			}
		}
		if c.Kind == "dispatch" {
			if v.Submission != "prepared" {
				if v.Task != "" {
					c.Kind = "poll"
				} else {
					v.Submission = "submission_unknown"
					v.End(now, "failed", "submission_unknown", "The previous send could not be confirmed.")
					if err := saveExternalRun(ctx, tx, v); err != nil {
						return err
					}
					_, err = tx.Exec(ctx, "UPDATE external_agent_commands SET state='done',lease_token=NULL,lease_until=NULL WHERE id=$1 AND tenant_id=$2", c.ID, v.Owner.Tenant)
					return err
				}
			} else {
				// Revalidate owner, generation and revision immediately before dispatch.
				if v.Owner.Origin != "agent_call" {
					err = externalRuntimeOwner(ctx, tx, v)
				}
				if err != nil {
					if !errors.Is(err, domain.ErrForbidden) {
						return err
					}
					v.End(now, "failed", "permission_denied", "The initiator no longer has access.")
				} else if err = pinExternalAsset(ctx, tx, v); err != nil {
					if !errors.Is(err, domain.ErrExternalConflict) && !errors.Is(err, domain.ErrExternalPageClosed) && !errors.Is(err, domain.ErrAgentMissing) && !errors.Is(err, domain.ErrExternalTest) {
						return err
					}
					v.End(now, "failed", "agent_unavailable", "The verified Agent configuration is no longer available.")
				} else if !v.Logical.After(now) {
					v.End(now, "ended", "logical_deadline_exceeded", "Workflow execution budget was exhausted.")
				}
				if v.State == "waiting" {
					if err = reserveExternalContext(ctx, tx, v, now); err != nil {
						return err
					}
				}
				if v.State == "waiting" {
					if err = freezeExternalTargets(ctx, tx, v); err != nil {
						return err
					}
					v.Submission, v.Dispatched = "send_started", &now
					if v.Policy.Wait != nil {
						wait := now.Add(time.Duration(*v.Policy.Wait) * time.Second)
						v.Wait = &wait
					}
				} else {
					v.Submission = "rejected"
				}
				if err := saveExternalRun(ctx, tx, v); err != nil {
					return err
				}
			}
		}
		var endpointKey string
		if c.Kind == "cancel" || c.Kind == "poll" {
			// Serialize capacity decisions per workspace, including leases held by
			// the classic worker. Never keep the database connection during I/O.
			if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "external/query/"+v.Owner.Tenant); err != nil {
				return err
			}
			var endpoint string
			if err = tx.QueryRow(ctx, `SELECT interface_url FROM external_agent_connection_revisions WHERE tenant_id=$1 AND id=$2 AND agent_id=$3 FOR SHARE`, v.Owner.Tenant, v.Revision, v.Agent).Scan(&endpoint); err != nil {
				return err
			}
			key, _ := json.Marshal(endpoint)
			endpointKey = domain.ExternalDigest(string(key))
			var full bool
			if err = tx.QueryRow(ctx, `SELECT count(*)>=$4 OR count(*) FILTER (WHERE endpoint_key=$5)>=$6 OR count(*) FILTER (WHERE invocation_id=$7)>0
     FROM external_agent_commands WHERE tenant_id=$1 AND id<>$2 AND kind IN ('poll','cancel') AND state IN ('leased','go_leased') AND lease_until>$3`,
				v.Owner.Tenant, c.ID, now, limits.WorkspaceConcurrency, endpointKey, limits.EndpointConcurrency, v.ID).Scan(&full); err != nil {
				return err
			}
			if full {
				_, err = tx.Exec(ctx, `UPDATE external_agent_commands SET state='go_ready',lease_until=NULL,lease_token=NULL,next_run_at=$3 WHERE tenant_id=$1 AND id=$2`, v.Owner.Tenant, c.ID, now.Add(time.Duration(limits.QueryDefer)*time.Second))
				return err
			}
		}
		if err = claimExternalSupplement(ctx, tx, c); err != nil {
			return err
		}
		if c.Kind == "cancel" {
			if v.CancelStarted {
				c.Kind = "poll"
			} else {
				v.CancelStarted = true
				if err := saveExternalRun(ctx, tx, v); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(ctx, `UPDATE external_agent_commands SET state='go_leased',kind=$5,lease_token=$3,lease_until=$4,
   endpoint_key=nullif($6,''),fence=fence+1,attempts=attempts+1 WHERE tenant_id=$1 AND id=$2`, v.Owner.Tenant, c.ID, c.Lease, now.Add(lease), c.Kind, endpointKey)
		command = c
		return err
	})
	return command, err
}

func (s *Store) FinishExternal(ctx context.Context, c *domain.ExternalCommand) error {
	if len(c.Files) > 0 {
		defer s.discardExternalCallFiles(ctx, c)
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		v := c.Run
		var latest domain.ExternalRun
		var version int
		err := tx.QueryRow(ctx, `SELECT i.runtime_snapshot,i.version FROM external_agent_commands c
   JOIN external_agent_invocations i ON i.id=c.invocation_id AND i.tenant_id=c.tenant_id
   WHERE c.tenant_id=$1 AND c.id=$2 AND c.lease_token=$3 AND c.state='go_leased'
   AND i.id=$4 AND i.deleted_at IS NULL FOR UPDATE OF i,c`, v.Owner.Tenant, c.ID, c.Lease, v.ID).Scan(&latest, &version)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if v.Owner.Origin == "agent_call" && v.Task != "" && latest.Task == "" {
			if err = checkExternalTask(ctx, tx, c); err != nil {
				return err
			}
		}
		if version != v.Version {
			if latest.State == "stopped" {
				latest.Task, latest.Context, latest.Remote, latest.Submission = v.Task, v.Context, v.Remote, v.Submission
				*v = latest
				c.Next, c.Retry = "", nil
			} else if latest.Cancel == "requested" {
				v.CancelTrigger = latest.CancelTrigger
				if v.State == "waiting" && !v.CancelStarted {
					v.Cancel, v.CancelUntil = latest.Cancel, latest.CancelUntil
					c.Next, c.Due = "cancel", time.Now().UTC()
				}
				if c.Retry != nil && latest.CancelTrigger != "timeout" {
					c.Retry = nil
					c.Next = ""
					v.End(time.Now().UTC(), "ended", "external_task_canceled", "Cancellation confirmed.")
				}
			} else {
				return domain.ErrExternalConflict
			}
			v.Version = version
		}
		if c.Retry != nil && v.Owner.Origin == "overview_test" {
			// Give the retry its own leases. A revoked part invalidates the
			// whole batch without leaving a partially bound child behind.
			err = pgx.BeginFunc(ctx, tx, func(nested pgx.Tx) error { return bindTestInputs(ctx, nested, c.Retry) })
			if errors.Is(err, domain.ErrExternalGone) {
				c.Retry = nil
				v.End(time.Now().UTC(), "failed", "file_lease_expired", "The test input lease is absent or expired.")
			} else if err != nil {
				return err
			}
		}
		if err := publishExternalCallFiles(ctx, tx, c); err != nil {
			return err
		}
		if err := saveExternalRun(ctx, tx, v); err != nil {
			return err
		}
		if v.Owner.Origin == "agent_call" && !c.Background && (v.State != "waiting" || latest.Remote != v.Remote || v.Job["agent_call_action"] != nil) {
			if _, err = tx.Exec(ctx, `UPDATE go_agent_call_jobs SET due_at=timezone('UTC',clock_timestamp())
 WHERE tenant_id=$1 AND call_id=$2 AND observer IS NULL`, v.Owner.Tenant, v.ID); err != nil {
				return err
			}
		}
		if err := settleExternalContext(ctx, tx, v); err != nil {
			return err
		}
		if len(c.Observations) != 0 {
			if err = recordExternalTrace(ctx, tx, v, c.Observations); err != nil {
				return err
			}
		}
		if c.Receipt != nil && c.Receipt.Tokens != nil {
			_, err = tx.Exec(ctx, `INSERT INTO external_agent_trace_usage_summaries(invocation_id,tenant_id,total_tokens,source_path,adapter,revision,updated_at)
    VALUES($1,$2,$3,'metadata.usage.totalTokens','dify.metadata-usage-total-tokens.v1',1,now()) ON CONFLICT DO NOTHING`, v.ID, v.Owner.Tenant, *c.Receipt.Tokens)
			if err != nil {
				return err
			}
		}
		if err = enqueueExternalTrace(ctx, tx, v, c.TraceInputs); err != nil {
			return err
		}
		if c.Retry != nil {
			if err = insertExternalRun(ctx, tx, c.Retry, c.Due); err != nil {
				return err
			}
		}
		state, kind := "done", c.Kind
		if c.Next != "" {
			state, kind = "go_ready", c.Next
		}
		if c.Due.IsZero() {
			c.Due = time.Now().UTC()
		}
		_, err = tx.Exec(ctx, `UPDATE external_agent_commands SET state=$3,kind=$4,next_run_at=$5,lease_token=NULL,
   lease_until=NULL,background=$6 WHERE tenant_id=$1 AND id=$2 AND lease_token=$7`, v.Owner.Tenant, c.ID, state, kind, c.Due, c.Background, c.Lease)
		return err
	})
}
