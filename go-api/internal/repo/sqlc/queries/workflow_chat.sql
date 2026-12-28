-- name: ChatflowAnswerSuffix :one
-- A pause persists its prefix in messages. A later moderation replacement
-- discards that prefix as well as any earlier deltas from the current phase.
SELECT coalesce(string_agg(convert_from(e.body,'UTF8')::json->'data'->>
 (CASE WHEN e.kind='message_replace' THEN 'answer' ELSE 'text' END),'' ORDER BY e.seq),'')::text AS suffix,
 coalesce(bool_or(e.kind='message_replace'),false)::boolean AS replaced
FROM go_workflow_events e
WHERE e.tenant_id=sqlc.arg(tenant)::text::uuid AND e.app_id=sqlc.arg(app)::text::uuid
 AND e.run_id=sqlc.arg(run_id)::text::uuid AND e.kind IN ('text_chunk','message_replace')
 AND e.seq>=coalesce((SELECT max(p.seq) FROM go_workflow_events p
  WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
   AND p.run_id=sqlc.arg(run_id)::text::uuid AND p.kind IN ('workflow_paused','message_replace')),0);

-- name: ChatflowModelUsage :many
SELECT n.node_id,coalesce((n.outputs::json->'usage')::text,'{}')::text AS usage,
 CASE WHEN n.node_type='llm' THEN coalesce(n.outputs::json->>'reasoning_content','') ELSE '' END::text AS reasoning
FROM workflow_node_executions n
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.workflow_run_id=sqlc.arg(run_id)::text::uuid
 AND n.node_type IN ('llm','question-classifier','parameter-extractor','agent','knowledge-retrieval','knowledge-retrieval-v2')
 AND n.status='succeeded' AND n.outputs IS NOT NULL AND n.outputs<>''
ORDER BY n.index;

-- name: FinishChatflowMessage :execrows
UPDATE messages m SET answer=(CASE WHEN sqlc.arg(replaced)::boolean THEN '' ELSE m.answer END)||sqlc.arg(suffix)::text,updated_at=clock_timestamp(),
 status=sqlc.arg(status_)::text,error=nullif(sqlc.arg(failure)::text,''),
 message_tokens=sqlc.arg(prompt_tokens)::int,answer_tokens=sqlc.arg(completion_tokens)::int,
 message_unit_price=sqlc.arg(prompt_unit_price)::text::numeric,message_price_unit=sqlc.arg(prompt_price_unit)::text::numeric,
 answer_unit_price=sqlc.arg(completion_unit_price)::text::numeric,answer_price_unit=sqlc.arg(completion_price_unit)::text::numeric,
 -- Metadata keeps the exact amount when the legacy numeric(10,7) cannot hold it.
 total_price=CASE WHEN round(sqlc.arg(total_price)::text::numeric,7)<1000 THEN sqlc.arg(total_price)::text::numeric END,
 currency=sqlc.arg(currency)::text,
 provider_response_latency=sqlc.arg(elapsed)::double precision,
 message_metadata=(coalesce(nullif(m.message_metadata,''),'{}')::jsonb||sqlc.arg(metadata)::text::jsonb)::text
FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.app_id=a.id AND m.conversation_id=c.id
 AND m.id=sqlc.arg(message_id)::text::uuid AND m.workflow_run_id=sqlc.arg(run_id)::text::uuid
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL));

-- name: ChatflowReply :one
SELECT m.id::text AS id,m.conversation_id::text AS conversation,m.created_at,m.answer,
 coalesce(nullif(m.message_metadata,''),'{}')::text AS metadata,m.status,coalesce(m.error,'')::text AS failure
FROM messages m JOIN conversations c ON c.id=m.conversation_id AND c.app_id=m.app_id JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND m.app_id=sqlc.arg(app)::text::uuid
 AND m.workflow_run_id=sqlc.arg(run_id)::text::uuid AND NOT c.is_deleted
 AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL)) AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
ORDER BY m.created_at DESC,m.id DESC LIMIT 1;

-- name: SaveChatflowSources :execrows
UPDATE messages m SET message_metadata=(coalesce(nullif(m.message_metadata,''),'{}')::jsonb||
 jsonb_build_object('retriever_resources',sqlc.arg(sources)::text::jsonb))::text
FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.conversation_id=c.id AND c.app_id=m.app_id
 AND m.id=sqlc.arg(message_id)::text::uuid AND m.workflow_run_id=sqlc.arg(run_id)::text::uuid;
