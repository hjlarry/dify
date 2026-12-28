-- name: AppRunOwner :one
SELECT created_by::text AS actor,replace(created_by_role,'_','-')::text AS actor_role
FROM workflow_runs WHERE id=sqlc.arg(run_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid;

-- name: ExecutionCursor :one
SELECT j.event_seq,coalesce(j.pause_id::text,'')::text AS pause_id
FROM go_workflow_jobs j WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid AND j.run_id=sqlc.arg(run_id)::text::uuid;

-- name: ExecutionSnapshotNodes :many
SELECT n.id::text AS id,coalesce(n.node_execution_id,n.id::text)::text AS execution,n.node_id,n.title,n.node_type,n.status,
 n.index,n.created_at,n.finished_at,n.elapsed_time,coalesce(n.predecessor_node_id,'')::text AS previous,
 coalesce(n.execution_metadata,'{}')::text AS metadata
FROM workflow_node_executions n
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid AND n.workflow_id=sqlc.arg(workflow)::text::uuid
 AND n.workflow_run_id=sqlc.arg(run_id)::text::uuid AND n.triggered_from IN ('workflow-run','single-step')
ORDER BY n.index,n.created_at,n.id;

-- name: IsDraftExecution :one
SELECT EXISTS(SELECT 1 FROM workflows w WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND w.id=sqlc.arg(workflow)::text::uuid AND w.version='draft')::boolean;

-- name: AccountRunApp :one
SELECT r.app_id::text AS app FROM workflow_runs r INNER JOIN apps a ON r.app_id=a.id AND r.tenant_id=a.tenant_id
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.id=sqlc.arg(run_id)::text::uuid AND r.created_by_role='account'
AND r.created_by=sqlc.arg(actor)::text::uuid AND a.mode IN ('workflow','advanced-chat');
