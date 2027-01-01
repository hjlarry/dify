-- name: LockAgentCall :one
SELECT c.* FROM agent_calls c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
 AND c.root_run_id=sqlc.arg(root)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid
 AND c.id=sqlc.arg(call_id)::text::uuid AND c.target_kind IN ('dify','temporary','external') FOR UPDATE;

-- name: LockAgentCallContext :one
SELECT x.* FROM agent_call_contexts x
 WHERE x.tenant_id=sqlc.arg(tenant)::text::uuid AND x.id=sqlc.arg(context_id)::text::uuid
 FOR UPDATE;

-- name: AgentCallDispatchOwner :one
SELECT p.* FROM agent_call_parent_runs p JOIN agent_calls c
 ON p.id=c.parent_run_id AND p.tenant_id=c.tenant_id AND p.root_run_id=c.root_run_id
WHERE c.id=sqlc.arg(call_id)::text::uuid AND c.dispatch_token=sqlc.arg(token)::text::uuid
 AND c.target_kind IN ('dify','temporary');

-- name: AgentCallMessageByKey :one
SELECT m.* FROM agent_call_messages m
WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.call_id=sqlc.arg(call_id)::text::uuid
 AND m.message_key_digest=sqlc.arg(digest);

-- name: AppendAgentCallMessage :one
INSERT INTO agent_call_messages(id,tenant_id,call_id,sequence,message_key,message_key_digest,fingerprint,kind,payload,log_payload,material_ids,question_sequence,unavailable,created_at)
SELECT gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(call_id)::text::uuid,coalesce(max(m.sequence),0)+1,
 sqlc.arg(message_key),sqlc.arg(digest),sqlc.arg(fingerprint),sqlc.arg(kind),sqlc.arg(payload)::jsonb,sqlc.arg(log_payload)::jsonb,
 sqlc.narg(material_ids)::jsonb,nullif(sqlc.arg(question)::int,0),sqlc.arg(unavailable),timezone('UTC',clock_timestamp())
FROM agent_call_messages m WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.call_id=sqlc.arg(call_id)::text::uuid
RETURNING *;

-- name: AgentCallMessagePage :many
SELECT m.* FROM agent_call_messages m
WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.call_id=sqlc.arg(call_id)::text::uuid
 AND m.sequence>sqlc.arg(cursor_seq)::int AND (NOT sqlc.arg(supplements)::boolean OR m.kind='supplement')
ORDER BY m.sequence LIMIT sqlc.arg(page_size)::int;

-- name: AgentCallQuestions :many
SELECT m.sequence, (m.question_seen_at IS NOT NULL)::boolean AS seen, (EXISTS(SELECT 1 FROM agent_call_messages r WHERE r.tenant_id=m.tenant_id AND r.call_id=m.call_id
 AND r.kind='supplement' AND r.question_sequence=m.sequence))::boolean AS answered
FROM agent_call_messages m WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.call_id=sqlc.arg(call_id)::text::uuid
 AND m.kind='needs_input' AND (sqlc.arg(question)::int=0 OR m.sequence=sqlc.arg(question)::int)
ORDER BY m.sequence DESC;

-- name: LastAgentCallSupplement :one
SELECT coalesce(max(sequence),0)::int AS seq FROM agent_call_messages
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND call_id=sqlc.arg(call_id)::text::uuid AND kind='supplement';

-- name: SealAgentCallInput :execrows
UPDATE agent_calls SET input_closed_at=coalesce(input_closed_at,timezone('UTC',clock_timestamp())),
 input_closed_sequence=nullif(sqlc.arg(question)::int,0)
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(call_id)::text::uuid
 AND (input_closed_sequence IS NULL OR input_closed_sequence=sqlc.arg(question)::int);

-- name: RecordExternalCallState :execrows
UPDATE agent_calls SET last_execution_state=sqlc.arg(remote_state)::text,
 wait_ended_at=CASE WHEN sqlc.arg(blocked)::text<>'' THEN coalesce(wait_ended_at,timezone('UTC',clock_timestamp())) ELSE wait_ended_at END,
 wait_ended_reason=coalesce(wait_ended_reason,nullif(sqlc.arg(blocked)::text,'')),
 stop_requested_at=CASE WHEN sqlc.arg(blocked)::text<>'' THEN coalesce(stop_requested_at,timezone('UTC',clock_timestamp())) ELSE stop_requested_at END,
 stop_requested_reason=coalesce(stop_requested_reason,nullif(sqlc.arg(blocked)::text,''))
WHERE id=sqlc.arg(call_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND dispatch_token=sqlc.arg(token)::text::uuid AND target_kind='external' AND terminal_at IS NULL;
