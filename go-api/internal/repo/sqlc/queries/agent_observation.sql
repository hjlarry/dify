-- name: DueAgentCalls :many
SELECT c.id::text FROM agent_calls c JOIN agent_call_parent_runs p
 ON p.id=c.parent_run_id AND p.tenant_id=c.tenant_id AND p.root_run_id=c.root_run_id
WHERE c.terminal_at IS NULL AND c.target_kind IN ('dify','temporary')
 AND (c.next_poll_at IS NULL OR c.next_poll_at<=timezone('UTC',statement_timestamp()))
 AND (c.status='queued' OR (c.dispatch_token IS NOT NULL AND ((c.execution_ref IS NOT NULL AND c.status IN ('running','outcome_unknown','stop_unconfirmed')
 AND (c.status='running' OR coalesce(c.deadline_at,p.deadline_at)>=timezone('UTC',statement_timestamp())-interval '5 minutes')) OR (c.execution_ref IS NULL AND (
 (c.status='dispatching' AND coalesce(c.dispatch_lease_until,c.created_at+sqlc.arg(lease_ms)::bigint*interval '1 millisecond')<=timezone('UTC',statement_timestamp()))
 OR (c.status IN ('outcome_unknown','stop_unconfirmed') AND (coalesce(c.deadline_at,p.deadline_at)>=timezone('UTC',statement_timestamp())-interval '5 minutes'
 OR (c.status='outcome_unknown' AND c.stop_requested_at IS NULL AND coalesce(c.deadline_at,p.deadline_at)<=timezone('UTC',statement_timestamp())))))))))
ORDER BY coalesce(c.next_poll_at,c.created_at),c.created_at,c.id LIMIT 64;

-- name: ReserveCallLookup :execrows
UPDATE agent_calls c SET next_poll_at=timezone('UTC',statement_timestamp())+sqlc.arg(retry_ms)::bigint*interval '1 millisecond'
FROM agent_call_parent_runs p
WHERE p.id=c.parent_run_id AND p.tenant_id=c.tenant_id AND p.root_run_id=c.root_run_id
 AND c.id=sqlc.arg(call_id)::text::uuid AND c.dispatch_token=sqlc.arg(token)::text::uuid
 AND c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid
 AND c.terminal_at IS NULL AND c.target_kind IN ('dify','temporary')
 AND (c.next_poll_at IS NULL OR c.next_poll_at<=timezone('UTC',statement_timestamp()))
 AND c.execution_ref IS NULL AND (
 (c.status='dispatching' AND coalesce(c.dispatch_lease_until,c.created_at+sqlc.arg(lease_ms)::bigint*interval '1 millisecond')<=timezone('UTC',statement_timestamp()))
 OR (c.status IN ('outcome_unknown','stop_unconfirmed') AND (coalesce(c.deadline_at,p.deadline_at)>=timezone('UTC',statement_timestamp())-interval '5 minutes'
 OR (c.status='outcome_unknown' AND c.stop_requested_at IS NULL AND coalesce(c.deadline_at,p.deadline_at)<=timezone('UTC',statement_timestamp())))));

-- name: ClaimCallObservation :one
UPDATE agent_calls c SET poll_token=gen_random_uuid(),next_poll_at=timezone('UTC',statement_timestamp())+interval '30 seconds'
FROM agent_call_parent_runs p
WHERE p.id=c.parent_run_id AND p.tenant_id=c.tenant_id AND p.root_run_id=c.root_run_id
 AND c.id=sqlc.arg(call_id)::text::uuid AND c.dispatch_token=sqlc.arg(token)::text::uuid
 AND c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid
 AND c.terminal_at IS NULL AND c.target_kind IN ('dify','temporary')
 AND (c.next_poll_at IS NULL OR c.next_poll_at<=timezone('UTC',statement_timestamp()))
 AND c.execution_ref IS NOT NULL AND c.status IN ('running','outcome_unknown','stop_unconfirmed')
 AND (c.status='running' OR coalesce(c.deadline_at,p.deadline_at)>=timezone('UTC',statement_timestamp())-interval '5 minutes')
RETURNING c.poll_token::text AS observer,coalesce(c.event_cursor,'0-0')::text AS position,
 (c.cancel_dispatched_at IS NOT NULL)::boolean AS stop_sent;

-- name: AdvanceCallObservation :execrows
UPDATE agent_calls c SET poll_token=NULL,event_cursor=sqlc.arg(position)::text,
 next_poll_at=timezone('UTC',statement_timestamp())+sqlc.arg(delay_ms)::bigint*interval '1 millisecond'
WHERE c.id=sqlc.arg(call_id)::text::uuid AND c.tenant_id=sqlc.arg(tenant)::text::uuid
 AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.poll_token=sqlc.arg(observer)::text::uuid
 AND c.dispatch_token=sqlc.arg(token)::text::uuid;
