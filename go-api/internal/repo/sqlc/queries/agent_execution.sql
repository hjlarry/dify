-- name: BindChildExecution :execrows
UPDATE agent_calls SET execution_ref=sqlc.arg(execution)::text,
 last_execution_state=CASE WHEN terminal_at IS NULL THEN 'running' ELSE last_execution_state END,
 status=CASE WHEN status='dispatching' OR (status='outcome_unknown' AND stop_requested_at IS NULL)
 THEN 'running' ELSE status END
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(call_id)::text::uuid
 AND dispatch_token=sqlc.arg(token)::text::uuid AND (execution_ref IS NULL OR execution_ref=sqlc.arg(execution)::text);

-- name: WakeAgentCallJob :exec
UPDATE go_agent_call_jobs SET due_at=timezone('UTC',clock_timestamp())
WHERE call_id=sqlc.arg(call_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: DropAgentCallJob :exec
DELETE FROM go_agent_call_jobs WHERE call_id=sqlc.arg(call_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: RecordCallUncertainty :execrows
UPDATE agent_calls SET status=CASE WHEN stop_requested_at IS NULL THEN 'outcome_unknown' ELSE 'stop_unconfirmed' END,
 terminal_reason=sqlc.arg(reason)::text, wait_ended_at=coalesce(wait_ended_at,timezone('UTC',clock_timestamp())),
 wait_ended_reason=coalesce(wait_ended_reason,sqlc.arg(reason)::text)
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(call_id)::text::uuid
 AND dispatch_token=sqlc.arg(token)::text::uuid AND terminal_at IS NULL;

-- name: RecordCallCancelReceipt :execrows
UPDATE agent_calls SET cancel_dispatched_at=coalesce(cancel_dispatched_at,timezone('UTC',clock_timestamp()))
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(call_id)::text::uuid
 AND dispatch_token=sqlc.arg(token)::text::uuid AND stop_requested_at IS NOT NULL AND execution_ref IS NOT NULL;

-- name: FinishAgentCall :execrows
UPDATE agent_calls c SET status=sqlc.arg(status)::text, next_poll_at=NULL, terminal_key=sqlc.arg(terminal_key)::text,
 terminal_reason=nullif(sqlc.arg(reason)::text,''),terminal_fingerprint=sqlc.arg(fingerprint)::text,
 output_data=sqlc.narg(result)::jsonb,log_output=sqlc.narg(log_output)::jsonb,
 terminal_at=timezone('UTC',clock_timestamp()),last_execution_state=nullif(sqlc.arg(last_state)::text,''),
 terminal_message_sequence=CASE WHEN sqlc.arg(status)::text IN ('failed','stopped') THEN
 (SELECT coalesce(max(m.sequence),0) FROM agent_call_messages m WHERE m.tenant_id=c.tenant_id AND m.call_id=c.id) END,
 stop_confirmed_at=CASE WHEN sqlc.arg(status)::text='stopped' THEN timezone('UTC',clock_timestamp()) END,
 stop_confirmed_source=nullif(sqlc.arg(confirmation)::text,'')
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(call_id)::text::uuid AND c.terminal_at IS NULL
 AND c.dispatch_token IS NOT DISTINCT FROM nullif(sqlc.arg(token)::text,'')::uuid;

-- name: ReleaseAgentCallContext :execrows
UPDATE agent_call_contexts SET active_call_id=NULL WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=sqlc.arg(context_id)::text::uuid AND active_call_id=sqlc.arg(call_id)::text::uuid AND generation=sqlc.arg(generation);
