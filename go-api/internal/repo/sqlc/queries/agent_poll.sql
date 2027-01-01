-- name: ConfirmAgentCallQuestions :execrows
UPDATE agent_call_messages m SET question_seen_at=coalesce(m.question_seen_at,timezone('UTC',clock_timestamp()))
FROM agent_calls c, jsonb_to_recordset(sqlc.arg(seen)::jsonb) AS s(call_id uuid, sequence int)
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid
 AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.target_kind IN ('dify','temporary','external')
 AND m.tenant_id=c.tenant_id AND m.call_id=c.id AND m.kind='needs_input'
 AND m.call_id=s.call_id AND m.sequence=s.sequence;

-- name: CallQuestionAnchor :one
SELECT m.call_id::text AS call_id,m.sequence FROM agent_call_messages m
 JOIN agent_calls c ON c.id=m.call_id AND c.tenant_id=m.tenant_id
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid
 AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.target_kind IN ('dify','temporary','external')
 AND m.id=sqlc.arg(cursor_id)::text::uuid AND m.kind='needs_input';

-- name: PendingAgentQuestions :many
SELECT m.id::text AS message_id,m.call_id::text AS call_id,m.sequence,m.payload,
 (c.input_closed_sequence IS NOT NULL)::boolean AS expired
FROM agent_call_messages m JOIN agent_calls c ON c.id=m.call_id AND c.tenant_id=m.tenant_id
 LEFT JOIN agent_call_contexts x ON x.id=c.context_id AND x.tenant_id=c.tenant_id
 AND x.active_call_id=c.id AND x.generation=c.context_generation
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid
 AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.target_kind IN ('dify','temporary','external')
 AND m.kind='needs_input' AND m.question_seen_at IS NULL
 AND (sqlc.arg(anchor)::text='' OR (c.id,m.sequence)>(nullif(sqlc.arg(anchor)::text,'')::uuid,sqlc.arg(seq)::int))
 AND jsonb_typeof(m.payload->'question')='string' AND btrim(m.payload->>'question',sqlc.arg(spaces)::text)<>''
 AND ((c.target_kind='external' AND m.payload->>'kind' IN ('authorization_required','input_unavailable')) OR
 (x.id IS NOT NULL AND c.terminal_at IS NULL AND c.stop_requested_at IS NULL
 AND (c.input_closed_sequence IS NULL OR c.input_closed_sequence=m.sequence)
 AND (c.deadline_at IS NULL OR c.deadline_at>timezone('UTC',statement_timestamp()))
 AND (c.status IN ('queued','dispatching','running') OR (c.target_kind<>'external' AND c.status='outcome_unknown' AND c.execution_ref IS NOT NULL))))
 AND NOT EXISTS(SELECT 1 FROM agent_call_messages r WHERE r.tenant_id=c.tenant_id AND r.call_id=c.id
  AND r.kind='supplement' AND r.question_sequence=m.sequence)
ORDER BY c.id,m.sequence LIMIT sqlc.arg(page_size)::int;

-- name: CallTerminalAnchor :one
SELECT c.terminal_at FROM agent_calls c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid
 AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.target_kind IN ('dify','temporary','external')
 AND c.id=sqlc.arg(cursor_id)::text::uuid AND c.terminal_at IS NOT NULL;

-- name: PendingAgentTerminals :many
SELECT c.* FROM agent_calls c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid
 AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.target_kind IN ('dify','temporary','external')
 AND c.terminal_at IS NOT NULL AND c.delivery_consumed_at IS NULL
 AND (sqlc.arg(anchor)::text='' OR (c.terminal_at,c.id)>(sqlc.arg(anchor_time)::timestamp,nullif(sqlc.arg(anchor)::text,'')::uuid))
ORDER BY c.terminal_at,c.id LIMIT 100 FOR UPDATE;

-- name: HasLiveAgentCalls :one
SELECT EXISTS(SELECT 1 FROM agent_calls c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid
 AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.target_kind IN ('dify','temporary','external') AND c.terminal_at IS NULL)::boolean;

-- name: ParentInputGaps :many
SELECT c.id::text AS call_id,coalesce(c.delivery_token::text,'')::text AS token,
 (c.terminal_at IS NULL)::boolean AS settling
FROM agent_calls c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid
 AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.target_kind IN ('dify','temporary','external')
 AND c.input_closed_sequence IS NOT NULL AND c.delivery_consumed_at IS NULL
 AND (c.terminal_at IS NOT NULL OR (c.input_closed_at>timezone('UTC',statement_timestamp())-interval '5 seconds'
 AND c.stop_requested_at IS NULL AND (c.deadline_at IS NULL OR c.deadline_at>timezone('UTC',statement_timestamp()))))
FOR UPDATE;

-- name: SealAgentCallOutput :execrows
UPDATE agent_call_parent_runs p SET output_sealed_at=timezone('UTC',clock_timestamp())
WHERE p.id=sqlc.arg(launch)::text::uuid AND p.tenant_id=sqlc.arg(tenant)::text::uuid
 AND p.closed_at IS NULL AND p.output_sealed_at IS NULL AND p.deadline_at>timezone('UTC',clock_timestamp());

-- name: NestedCallOwner :one
SELECT p.* FROM agent_call_parent_runs p JOIN agent_calls c ON c.parent_run_id=p.id
 AND c.tenant_id=p.tenant_id AND c.root_run_id=p.root_run_id
WHERE c.id=sqlc.arg(call_id)::text::uuid AND c.tenant_id=sqlc.arg(tenant)::text::uuid
 AND c.root_run_id=sqlc.arg(root)::text::uuid AND c.target_id=sqlc.arg(agent)::text::uuid
 AND c.context_id=sqlc.arg(context_id)::text::uuid AND c.target_kind='dify'
 AND p.principal_kind=sqlc.arg(actor_role)::text AND p.principal_id=sqlc.arg(actor)::text::uuid;
