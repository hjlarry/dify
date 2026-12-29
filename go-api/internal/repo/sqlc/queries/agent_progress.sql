-- name: PreviousCallProgress :one
SELECT m.sequence,m.message_key,m.log_payload FROM agent_call_messages m
WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.call_id=sqlc.arg(call_id)::text::uuid
 AND m.kind='progress' AND m.message_key LIKE 'native-progress:%' AND m.message_key<>sqlc.arg(except_key)::text
ORDER BY m.sequence DESC LIMIT 1;

-- name: CallProgressHistory :many
SELECT m.sequence,m.log_payload FROM agent_call_messages m
WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.call_id=sqlc.arg(call_id)::text::uuid
 AND m.kind='progress' AND m.message_key LIKE 'native-progress:%'
 AND m.sequence>sqlc.arg(after_seq)::int AND m.sequence<=sqlc.arg(through)::int
ORDER BY m.sequence LIMIT 32;
