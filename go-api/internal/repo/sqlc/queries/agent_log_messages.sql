-- name: AgentLogMessages :many
SELECT m.id::text AS id,m.query,m.answer,m.status,m.error,coalesce(m.from_account_id::text,'')::text AS account_id,coalesce(m.from_end_user_id::text,'')::text AS end_id,
 m.message_tokens,m.answer_tokens,coalesce(nullif(m.total_price,0)::text,'0')::text AS price,m.currency,
 m.provider_response_latency AS latency,m.created_at,m.updated_at,coalesce(m.invoke_from,'')::text AS origin,
 coalesce(m.message_metadata,'')::text AS metadata
FROM messages m JOIN conversations c ON c.app_id=m.app_id AND c.id=m.conversation_id
WHERE m.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND m.id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: AgentLogFeedbacks :many
SELECT f.message_id::text AS id,f.rating,f.content,f.from_source FROM message_feedbacks f
WHERE f.app_id=sqlc.arg(app)::text::uuid AND f.message_id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND f.from_source IN ('user','admin')
ORDER BY f.created_at,f.id;

-- name: AgentLogThoughts :many
SELECT t.id::text AS id,t.message_id::text AS message_id,coalesce(t.message_chain_id::text,'')::text AS chain,
 t.position,t.thought,t.answer,t.tool,t.tool_input,t.created_at,t.observation,
 coalesce(t.message_files,'')::text AS files,t.tool_labels_str,t.tool_meta_str
FROM message_agent_thoughts t JOIN messages m ON m.id=t.message_id
JOIN conversations c ON c.id=m.conversation_id AND c.app_id=m.app_id
WHERE m.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND m.id=ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY t.message_id,t.position,t.id;

-- name: AgentLogExecution :one
SELECT n.title,n.status,n.error,n.created_by_role,n.created_by::text AS actor,
 coalesce(n.inputs,'')::text AS inputs,coalesce(n.outputs,'')::text AS outputs,
 coalesce(n.execution_metadata,'')::text AS metadata,coalesce(n.elapsed_time,0)::double precision AS latency
FROM go_workflow_agent_executions b JOIN workflow_node_executions n ON n.id=b.execution_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid AND n.id=sqlc.arg(execution)::text::uuid;

-- name: MarkAgentLogRead :one
-- Recheck the runtime association after serialization. The first reader
-- owns the read timestamp; reading must not move the conversation in lists.
WITH target AS MATERIALIZED (
 SELECT a.id FROM agents g JOIN apps a ON a.id=coalesce(g.backing_app_id,g.app_id)
  AND a.tenant_id=g.tenant_id AND a.mode='agent' AND a.status='normal'
 WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid
  AND g.agent_kind='dify_agent' AND g.status='active' AND a.id=sqlc.arg(app)::text::uuid
 FOR SHARE OF g,a
), marked AS (
 UPDATE conversations c SET read_at=timezone('UTC',clock_timestamp()),read_account_id=sqlc.arg(account)::text::uuid
 FROM target t WHERE c.id=sqlc.arg(conversation)::text::uuid AND c.app_id=t.id AND c.read_at IS NULL
)
SELECT id::text FROM target;
