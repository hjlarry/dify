-- name: AgentWorkOwner :one
SELECT p.* FROM agent_calls c JOIN agent_call_parent_runs p
 ON p.id=c.parent_run_id AND p.tenant_id=c.tenant_id AND p.root_run_id=c.root_run_id
WHERE c.id=sqlc.arg(call_id)::text::uuid AND c.target_kind IN ('dify','temporary','external');

-- name: OwnsAgentCallJob :one
SELECT EXISTS(SELECT FROM go_agent_call_jobs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND call_id=sqlc.arg(call_id)::text::uuid);

-- name: AgentCallCapacity :one
WITH slots AS (
 SELECT c.id,c.target_kind,c.root_run_id,c.capacity_parent_call_id,p.parent_call_id,c.stop_requested_at,
 (c.dispatch_token IS NOT NULL AND c.terminal_at IS NULL AND c.status IN ('running','dispatching')
 AND coalesce(c.deadline_at,p.deadline_at)>timezone('UTC',statement_timestamp())-interval '1 minute') AS busy,
 (c.status='queued' AND c.stop_requested_at IS NULL AND p.closed_at IS NULL AND p.output_sealed_at IS NULL
 AND p.deadline_at>timezone('UTC',statement_timestamp())
 AND coalesce(c.deadline_at,p.deadline_at)>timezone('UTC',statement_timestamp())
 AND (c.created_at,c.id)<(sqlc.arg(queued_at)::timestamp,sqlc.arg(call_id)::text::uuid)) AS older
 FROM agent_calls c JOIN agent_call_parent_runs p
 ON p.id=c.parent_run_id AND p.tenant_id=c.tenant_id AND p.root_run_id=c.root_run_id
 WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.target_kind IN ('dify','temporary','external')
 AND c.status IN ('queued','dispatching','running') AND c.terminal_at IS NULL)
SELECT count(*) FILTER (WHERE busy AND capacity_parent_call_id IS NULL) AS occupied,
 count(*) FILTER (WHERE older AND (target_kind='external')=(sqlc.arg(kind)::text='external')) AS earlier,
 count(*) FILTER (WHERE busy AND root_run_id=sqlc.arg(root)::text::uuid AND stop_requested_at IS NULL
 AND id=nullif(sqlc.arg(owner)::text,'')::uuid) AS owner_active,
 count(*) FILTER (WHERE (busy AND root_run_id=sqlc.arg(root)::text::uuid AND capacity_parent_call_id=nullif(sqlc.arg(owner)::text,'')::uuid)
 OR (older AND parent_call_id=nullif(sqlc.arg(owner)::text,'')::uuid)) AS borrowers
FROM slots;

-- name: DeferAgentCall :execrows
UPDATE go_agent_call_jobs SET due_at=timezone('UTC',clock_timestamp())+sqlc.arg(delay_ms)::bigint*interval '1 millisecond'
WHERE call_id=sqlc.arg(call_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PinAgentCallContext :execrows
UPDATE agent_call_contexts SET snapshot_id=sqlc.arg(pin)::text
WHERE id=sqlc.arg(context_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND active_call_id=sqlc.arg(call_id)::text::uuid AND generation=sqlc.arg(generation);

-- name: DispatchAgentCall :one
UPDATE agent_calls c SET status='dispatching',dispatch_token=sqlc.arg(token)::text::uuid,snapshot_id=sqlc.arg(pin)::text,
 dispatch_lease_until=timezone('UTC',clock_timestamp())+sqlc.arg(lease_ms)::bigint*interval '1 millisecond',
 capacity_parent_call_id=nullif(sqlc.arg(owner)::text,'')::uuid
WHERE c.id=sqlc.arg(call_id)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.tenant_id=sqlc.arg(tenant)::text::uuid
 AND c.status='queued' AND c.terminal_at IS NULL AND c.stop_requested_at IS NULL AND c.dispatch_token IS NULL
RETURNING c.*;
