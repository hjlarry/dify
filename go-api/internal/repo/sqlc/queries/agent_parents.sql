-- name: LockAgentCallWorkflow :one
SELECT r.created_at, (r.stop_requested_at IS NULL AND r.agent_calls_closed_at IS NULL
 AND r.status IN ('scheduled','running','paused'))::boolean AS active
FROM workflow_runs r WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid
 AND r.id=sqlc.arg(run_id)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid FOR UPDATE;

-- name: RegisterAgentParent :exec
INSERT INTO agent_call_parent_runs(id,tenant_id,app_id,root_run_id,parent_agent_id,principal_kind,principal_id,
 surface,deadline_at,conversation_id,workflow_run_id,parent_node_execution_id,parent_call_id,config,app_task_id,source_message_id)
VALUES (sqlc.arg(launch)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(root)::text::uuid,
 sqlc.arg(agent)::text::uuid,sqlc.arg(actor_role),sqlc.arg(actor)::text::uuid,sqlc.arg(surface),sqlc.arg(deadline),
 nullif(sqlc.arg(conversation)::text,'')::uuid,nullif(sqlc.arg(workflow)::text,'')::uuid,
 nullif(sqlc.arg(execution)::text,'')::uuid,nullif(sqlc.arg(parent_call)::text,'')::uuid,sqlc.arg(config),
 nullif(sqlc.arg(task)::text,'')::uuid,nullif(sqlc.arg(message)::text,'')::uuid)
ON CONFLICT (id) DO NOTHING;

-- name: LockAgentParent :one
SELECT p.* FROM agent_call_parent_runs p WHERE p.id=sqlc.arg(launch)::text::uuid FOR UPDATE;

-- name: BindAgentCallRun :one
UPDATE agent_call_parent_runs p SET native_run_id=sqlc.arg(native)::text::uuid
WHERE p.id=sqlc.arg(launch)::text::uuid AND (p.native_run_id IS NULL OR p.native_run_id=sqlc.arg(native)::text::uuid)
RETURNING p.*;

-- name: BoundAgentCallRun :one
SELECT p.* FROM agent_call_parent_runs p WHERE p.id=sqlc.arg(launch)::text::uuid AND p.native_run_id=sqlc.arg(native)::text::uuid;

-- name: LockAgentCallMessage :one
SELECT l.task_id::text FROM go_message_tasks l
JOIN messages m ON m.id=l.message_id AND m.app_id=l.app_id
JOIN conversations v ON v.id=m.conversation_id AND v.app_id=m.app_id
WHERE l.tenant_id=sqlc.arg(tenant)::text::uuid AND l.app_id=sqlc.arg(app)::text::uuid
 AND l.task_id=sqlc.arg(task)::text::uuid AND l.message_id=sqlc.arg(message_id)::text::uuid
 AND NOT l.stopping AND l.expires_at>clock_timestamp() AND NOT v.is_deleted
 AND v.id=sqlc.arg(conversation)::text::uuid FOR SHARE OF l;
