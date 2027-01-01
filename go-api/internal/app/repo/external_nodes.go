package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// EnterExternalNode anchors the send to a specific binding and execution. A
// lost response, another branch resuming, or a restarted worker must all use
// the same invocation, including its pinned connection and rendered inputs.
func (s *Store) EnterExternalNode(ctx context.Context, req domain.ExternalNodeRequest) (*domain.ExternalRun, error) {
	v := req.Run
	sc := v.Scope()
	if sc.App == "" || uuid.Validate(req.Workflow) != nil || uuid.Validate(v.Identity.ID) != nil || v.Identity.Frame == "" || v.Identity.Node == "" || v.Identity.WorkflowRun == "" && v.Owner.Origin != "node_debug" {
		return nil, domain.ErrExternalInput
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := externalRuntimeOwner(ctx, tx, v); err != nil {
			return err
		}
		var job []byte
		var bound string
		err := tx.QueryRow(ctx, `SELECT b.agent_id::text,b.binding_epoch,b.external_job_config
   FROM workflow_agent_node_bindings b JOIN workflows w ON w.tenant_id=b.tenant_id AND w.app_id=b.app_id
    AND w.id=b.workflow_id AND w.version=b.workflow_version
   WHERE b.tenant_id=$1 AND b.app_id=$2 AND b.workflow_id=$3 AND b.node_id=$4
    AND b.binding_type='roster_agent' AND b.agent_id IS NOT NULL AND b.current_snapshot_id IS NULL AND b.binding_epoch IS NOT NULL
    AND (($5='' AND w.version='draft') OR EXISTS(SELECT FROM workflow_runs r JOIN go_workflow_jobs j
       ON j.run_id=r.id AND j.tenant_id=r.tenant_id AND j.app_id=r.app_id AND j.task_id=r.task_id
       WHERE r.tenant_id=w.tenant_id AND r.app_id=w.app_id AND r.workflow_id=w.id AND r.id=nullif($5,'')::uuid
       AND r.created_by=$6 AND replace(r.created_by_role,'-','_')=$7 AND r.stop_requested_at IS NULL
       AND r.status='running' AND j.state='running'))
   FOR SHARE OF b,w`, sc.Tenant, sc.App, req.Workflow, v.Identity.Node, v.Identity.WorkflowRun, sc.Account, v.Owner.Role).Scan(&bound, &v.Identity.Epoch, &job)
		if err != nil {
			return externalNotFound(err)
		}
		if v.Agent != "" && v.Agent != bound {
			return domain.ErrExternalConflict
		}
		v.Agent = bound
		v.Identity.Revision, err = req.Job.Revision(job, v.Identity.Epoch)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", sc.Tenant+v.ExecutionKey()); err != nil {
			return err
		}
		var latest domain.ExternalRun
		var deleted bool
		err = tx.QueryRow(ctx, `SELECT i.runtime_snapshot,i.deleted_at IS NOT NULL FROM external_agent_invocations i
    WHERE i.tenant_id=$1 AND i.app_id=$2 AND i.execution_key=$3 AND i.initiator_id=$4 AND i.origin=$5
     AND i.agent_id=$6 AND i.workflow_run_id IS NOT DISTINCT FROM nullif($7,'')::uuid
     AND ($8='' OR EXISTS(SELECT FROM external_agent_invocations a WHERE a.id=nullif($8,'')::uuid
       AND a.tenant_id=i.tenant_id AND a.app_id=i.app_id AND a.execution_key=i.execution_key AND a.agent_id=i.agent_id
       AND a.initiator_id=i.initiator_id AND a.origin=i.origin AND a.deleted_at IS NULL))
    ORDER BY i.sequence DESC LIMIT 1 FOR SHARE OF i`, sc.Tenant, sc.App, v.ExecutionKey(), sc.Account, v.Owner.Origin, v.Agent, v.Identity.WorkflowRun, req.WaitID).Scan(&latest, &deleted)
		if err == nil {
			if deleted || latest.Deleted {
				return domain.ErrExternalGone
			}
			if latest.Identity != v.Identity || latest.Owner.Role != v.Owner.Role || latest.Agent != v.Agent || latest.Scope() != v.Scope() {
				return domain.ErrExternalConflict
			}
			v = &latest
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if req.WaitID != "" {
			return domain.ErrExternalConflict
		}
		if !req.Enabled {
			return domain.ErrExternalDisabled
		}
		if err = pinExternalAsset(ctx, tx, v); err != nil {
			return err
		}
		return insertExternalRun(ctx, tx, v, v.Started)
	})
	return v, externalWriteError(err)
}

// A single-node test has no workflow job. Only consume results with a Go
// command and a matching, already-persisted debug pause. The final write is
// conditional so concurrent workers cannot publish the draft values twice.
func (s *Store) ReadyExternalDebug(ctx context.Context) (*domain.ExternalRun, string, error) {
	var v domain.ExternalRun
	var anchor string
	err := s.Pool.QueryRow(ctx, `SELECT latest.runtime_snapshot,a.id::text FROM workflow_node_executions n
	JOIN external_agent_invocations a ON a.tenant_id=n.tenant_id AND a.app_id=n.app_id AND a.node_execution_id=n.id
	 AND a.node_id=n.node_id AND a.initiator_id=n.created_by AND a.origin='node_debug' AND a.deleted_at IS NULL
	 AND a.id::text=n.execution_metadata::jsonb#>>'{agent_log,invocation_id}'
	 AND a.job_config#>>'{_node_debug,workflow_id}'=n.workflow_id::text
	JOIN external_agent_commands c ON c.tenant_id=a.tenant_id AND c.invocation_id=a.id AND c.command_key=a.id::text||':go'
	JOIN LATERAL (SELECT i.runtime_snapshot,i.local_state,i.deleted_at FROM external_agent_invocations i
	  WHERE i.tenant_id=a.tenant_id AND i.execution_key=a.execution_key AND i.agent_id=a.agent_id AND i.app_id=a.app_id
	   AND i.origin=a.origin AND i.initiator_id=a.initiator_id ORDER BY i.sequence DESC LIMIT 1) latest ON true
	WHERE n.status='paused' AND n.triggered_from='single-step' AND n.workflow_run_id IS NULL AND n.created_by_role='account'
	 AND latest.local_state NOT IN ('waiting','retry_pending') AND latest.deleted_at IS NULL
	ORDER BY n.created_at,n.id LIMIT 1`).Scan(&v, &anchor)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	return &v, anchor, err
}
