-- name: LockCallWorkspace :one
SELECT id::text FROM tenants WHERE id=sqlc.arg(tenant)::text::uuid AND status='normal' FOR UPDATE;

-- name: AgentCallRootCount :one
SELECT count(*) FROM agent_calls WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND root_run_id=sqlc.arg(root)::text::uuid;

-- name: AgentCallReplay :one
SELECT c.id::text AS call_id,coalesce(c.context_id::text,'')::text AS context_id,c.request_fingerprint
FROM agent_calls c JOIN agent_call_parent_runs p ON c.parent_run_id=p.id AND c.tenant_id=p.tenant_id
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.id=sqlc.arg(launch)::text::uuid AND p.principal_id=sqlc.arg(actor)::text::uuid
 AND p.principal_kind=sqlc.arg(actor_role) AND p.parent_agent_id=sqlc.arg(agent)::text::uuid
 AND c.idempotency_digest=sqlc.arg(digest);

-- name: LockCallPredecessor :one
SELECT x.id::text AS context_id,x.generation,(x.active_call_id IS NOT NULL)::boolean AS busy,(c.terminal_at IS NOT NULL)::boolean AS finished,
 coalesce(c.task_name,'')::text AS task_name,coalesce(c.snapshot_id,'')::text AS pin,
 coalesce(c.execution_ref IS NOT NULL AND x.snapshot_id=c.snapshot_id,false)::boolean AS pinned,
 coalesce(c.context_generation=x.generation,false)::boolean AS current_generation
FROM agent_calls c JOIN agent_call_contexts x ON x.id=c.context_id AND x.tenant_id=c.tenant_id
 AND c.target_kind=x.target_kind AND c.target_id=x.target_id
JOIN agent_call_parent_runs p ON p.id=sqlc.arg(launch)::text::uuid
 AND x.tenant_id=p.tenant_id AND x.app_id=p.app_id AND x.parent_agent_id=p.parent_agent_id
 AND x.principal_kind=p.principal_kind AND x.principal_id=p.principal_id AND x.surface=p.surface
 AND x.conversation_id IS NOT DISTINCT FROM p.conversation_id AND x.workflow_run_id IS NOT DISTINCT FROM p.workflow_run_id
 AND x.parent_node_execution_id IS NOT DISTINCT FROM p.parent_node_execution_id
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(previous)::text::uuid
 AND x.target_kind=sqlc.arg(kind) AND x.target_id=sqlc.arg(target)::text::uuid FOR UPDATE OF x;

-- name: NewAgentCallContext :one
INSERT INTO agent_call_contexts(id,tenant_id,app_id,parent_agent_id,principal_kind,principal_id,surface,
 conversation_id,workflow_run_id,parent_node_execution_id,target_kind,target_id,active_call_id,generation,snapshot_id)
SELECT uuidv7(),p.tenant_id,p.app_id,p.parent_agent_id,p.principal_kind,p.principal_id,p.surface,
 p.conversation_id,p.workflow_run_id,p.parent_node_execution_id,sqlc.arg(kind),sqlc.arg(target)::text::uuid,
 sqlc.arg(call_id)::text::uuid,1,nullif(sqlc.arg(pin)::text,'')
FROM agent_call_parent_runs p WHERE p.id=sqlc.arg(launch)::text::uuid AND p.tenant_id=sqlc.arg(tenant)::text::uuid
RETURNING id::text;

-- name: AdvanceAgentCallContext :one
UPDATE agent_call_contexts x SET active_call_id=sqlc.arg(call_id)::text::uuid,generation=x.generation+1
WHERE x.id=sqlc.arg(context_id)::text::uuid AND x.tenant_id=sqlc.arg(tenant)::text::uuid AND x.active_call_id IS NULL
 AND x.generation=sqlc.arg(generation) AND x.snapshot_id=sqlc.arg(pin)::text
RETURNING x.generation;

-- name: ExternalCallContinuation :one
SELECT i.remote_context_id::text AS carried
FROM agent_calls c JOIN external_agent_invocations i ON i.id=c.id AND i.tenant_id=c.tenant_id AND i.agent_id=c.target_id
 AND i.connection_revision_id::text=c.snapshot_id AND i.binding_epoch=c.context_id::text
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(previous)::text::uuid
 AND c.context_id=sqlc.arg(context_id)::text::uuid AND c.target_kind='external'
 AND c.target_id=sqlc.arg(agent)::text::uuid AND c.snapshot_id=sqlc.arg(pin)::text
 AND c.execution_ref=c.id::text AND c.terminal_at IS NOT NULL AND i.origin='agent_call' AND i.deleted_at IS NULL
 AND i.initiator_id=sqlc.arg(actor)::text::uuid AND i.app_id=sqlc.arg(app)::text::uuid
 AND i.runtime_snapshot->'scope'->>'actor_role'=sqlc.arg(actor_role)::text
 AND i.submission_state='accepted' AND i.remote_state IN ('completed','failed','rejected','canceled')
 AND i.remote_task_id<>'' AND i.remote_context_id<>'' AND i.response_payload->>'state' IN ('completed','failed','canceled')
 AND i.response_payload->>'task_id'=i.remote_task_id AND i.response_payload->>'context_id'=i.remote_context_id
FOR SHARE OF i;

-- name: EnqueueAgentCall :one
-- Keep classic recovery asleep for Go calls. The Go wakeup and call are committed together.
WITH enqueued AS (
INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,context_id,context_generation,previous_call_id,task_name,
 target_kind,target_id,snapshot_id,idempotency_digest,request_fingerprint,input_data,log_input,material_ids,
 status,output_format,created_at,deadline_at,next_poll_at)
SELECT sqlc.arg(call_id)::text::uuid,p.tenant_id,p.id,p.root_run_id,sqlc.arg(context_id)::text::uuid,sqlc.arg(generation)::int,
 nullif(sqlc.arg(previous)::text,'')::uuid,nullif(sqlc.arg(task_name)::text,''),sqlc.arg(kind)::text,sqlc.arg(target)::text::uuid,
 nullif(sqlc.arg(pin)::text,''),sqlc.arg(digest)::text,sqlc.arg(fingerprint)::text,sqlc.arg(input_data)::jsonb,
 sqlc.arg(log_input)::jsonb,sqlc.arg(materials)::jsonb,'queued',nullif(sqlc.arg(format)::text,''),timezone('UTC',clock_timestamp()),
 least(p.deadline_at,timezone('UTC',clock_timestamp())+sqlc.arg(timeout_ms)::bigint*interval '1 millisecond'),timestamp '9999-12-31'
FROM agent_call_parent_runs p WHERE p.id=sqlc.arg(launch)::text::uuid AND p.tenant_id=sqlc.arg(tenant)::text::uuid
 AND p.closed_at IS NULL AND p.output_sealed_at IS NULL AND p.deadline_at>timezone('UTC',clock_timestamp())
RETURNING id,tenant_id)
INSERT INTO go_agent_call_jobs (call_id,tenant_id) SELECT id,tenant_id FROM enqueued
RETURNING call_id::text;

-- name: LockCallRootWorkflow :one
SELECT (r.stop_requested_at IS NULL AND r.agent_calls_closed_at IS NULL AND r.status IN ('scheduled','running','paused'))::boolean AS active
FROM workflow_runs r WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.id=sqlc.arg(root)::text::uuid
 AND EXISTS(SELECT 1 FROM agent_call_parent_runs p WHERE p.root_run_id=r.id AND p.tenant_id=r.tenant_id
 AND p.workflow_run_id=r.id AND p.app_id=r.app_id AND p.parent_call_id IS NULL)
FOR UPDATE;
