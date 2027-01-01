-- name: EndExpiredCallWait :execrows
UPDATE agent_calls SET wait_ended_at=timezone('UTC',clock_timestamp()),wait_ended_reason='deadline_exceeded'
WHERE id=sqlc.arg(call_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND wait_ended_at IS NULL AND terminal_at IS NULL;

-- name: ReserveAgentCallResults :many
UPDATE agent_calls c SET delivery_token=gen_random_uuid(),delivery_offered_at=timezone('UTC',clock_timestamp())
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid
 AND c.id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND c.terminal_at IS NOT NULL
 AND c.delivery_token IS NULL AND c.delivery_consumed_at IS NULL
RETURNING c.id::text AS call_id,c.delivery_token::text AS token;

-- name: AgentCallProgressTail :many
WITH ranks AS (
 SELECT m.id,row_number() OVER (PARTITION BY m.call_id ORDER BY m.sequence DESC) AS recency
 FROM agent_call_messages m JOIN agent_calls c ON c.tenant_id=m.tenant_id AND c.id=m.call_id
 WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid
 AND c.id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND m.kind='progress'
 AND (m.sequence<=c.terminal_message_sequence OR (c.terminal_message_sequence IS NULL AND m.created_at<c.terminal_at)))
SELECT m.* FROM agent_call_messages m JOIN ranks r ON r.id=m.id
WHERE r.recency<=20 ORDER BY m.call_id,m.sequence;

-- name: LockResultReceipt :one
SELECT coalesce(c.delivery_checkpoint,'')::text AS checkpoint,(c.delivery_consumed_at IS NOT NULL)::boolean AS consumed
FROM agent_calls c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid
 AND c.root_run_id=sqlc.arg(root)::text::uuid AND c.id=sqlc.arg(call_id)::text::uuid AND c.target_kind IN ('dify','temporary','external')
 AND c.delivery_token=sqlc.arg(token)::text::uuid AND c.terminal_at IS NOT NULL AND c.delivery_offered_at IS NOT NULL FOR UPDATE;

-- name: AckAgentCallResult :execrows
UPDATE agent_calls c SET delivery_consumed_at=timezone('UTC',clock_timestamp()),delivery_checkpoint=sqlc.arg(checkpoint)::text
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.id=sqlc.arg(call_id)::text::uuid
 AND c.delivery_token=sqlc.arg(token)::text::uuid AND c.delivery_consumed_at IS NULL;
