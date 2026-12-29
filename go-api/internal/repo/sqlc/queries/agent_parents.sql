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

-- name: AgentOutputPublications :many
-- Only a completed Agent node can publish its validated top-level files.
-- A workflow can replay a node or retry structured output with another run.
SELECT DISTINCT ON (candidate.file_id) candidate.file_id::text AS file_id,p.id::text AS launch, p.native_run_id::text AS native
FROM workflow_node_executions n
JOIN agent_call_parent_runs p ON p.tenant_id=n.tenant_id AND p.app_id=n.app_id AND p.surface='workflow'
 AND p.workflow_run_id IS NOT DISTINCT FROM n.workflow_run_id
 AND p.parent_node_execution_id::text=coalesce(nullif(n.node_execution_id,''),n.id::text)
 AND replace(p.native_run_id::text,'-','')=replace(nullif(n.execution_metadata,'')::jsonb #>> '{agent_log,agent_backend,run_id}','-','')
CROSS JOIN LATERAL jsonb_array_elements_text(nullif(n.execution_metadata,'')::jsonb #> '{agent_log,published_tool_file_ids}') AS candidate(file_id)
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
 AND n.node_type IN ('agent','agent-v2') AND n.status='succeeded' AND p.parent_call_id IS NULL
 AND p.principal_id=sqlc.arg(actor)::text::uuid AND p.principal_kind=sqlc.arg(actor_role)
 AND ((n.workflow_run_id IS NULL AND n.id=nullif(sqlc.arg(standalone)::text,'')::uuid)
 OR n.workflow_run_id=nullif(sqlc.arg(run_id)::text,'')::uuid)
 AND candidate.file_id=ANY(sqlc.arg(file_ids)::text[])
ORDER BY candidate.file_id,n.finished_at DESC,n.id DESC;

-- name: ActiveMediaLaunch :many
SELECT p.id::text AS launch FROM agent_call_parent_runs p
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.native_run_id=sqlc.arg(native)::text::uuid AND p.parent_call_id IS NULL
 AND p.principal_id=sqlc.arg(actor)::text::uuid AND p.principal_kind=sqlc.arg(actor_role)
 AND p.closed_at IS NULL
LIMIT 2;
