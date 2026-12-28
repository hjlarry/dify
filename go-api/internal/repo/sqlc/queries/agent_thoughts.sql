-- name: SaveAgentThought :one
WITH live AS (
 SELECT m.id
 FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
 JOIN go_message_tasks l ON l.message_id=m.id AND l.app_id=a.id AND l.tenant_id=a.tenant_id
 WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.id=sqlc.arg(message_id)::text::uuid
 AND a.mode=sqlc.arg(mode_)::text AND a.mode IN ('agent-chat','agent')
 AND l.task_id=sqlc.arg(task)::text::uuid AND NOT l.stopping AND l.expires_at>clock_timestamp()
 FOR UPDATE OF l
)
INSERT INTO message_agent_thoughts AS t (id,message_id,position,thought,answer,tool,tool_input,observation,
 tool_process_data,message_files,tool_labels_str,tool_meta_str,created_by,created_by_role,
 message,message_token,message_unit_price,message_price_unit,answer_token,answer_unit_price,answer_price_unit,
 tokens,total_price,currency,latency)
SELECT sqlc.arg(thought_id)::text::uuid,l.id,sqlc.arg(ordinal)::int,sqlc.arg(thought)::text,sqlc.arg(answer_)::text,
 sqlc.arg(tool_)::text,sqlc.arg(input_)::text,sqlc.arg(observation)::text,nullif(sqlc.arg(process_)::text,''),
 sqlc.arg(files)::text,sqlc.arg(labels)::text,sqlc.arg(meta)::text,sqlc.arg(actor)::text::uuid,sqlc.arg(creator)::text,
 '',sqlc.arg(prompt_tokens)::int,sqlc.arg(prompt_unit)::text::numeric,sqlc.arg(prompt_price_unit)::text::numeric,
 sqlc.arg(completion_tokens)::int,sqlc.arg(completion_unit)::text::numeric,sqlc.arg(completion_price_unit)::text::numeric,
 sqlc.arg(tokens)::int,sqlc.arg(price)::text::numeric,sqlc.arg(currency)::text,sqlc.arg(latency)::double precision
FROM live l
ON CONFLICT (id) DO UPDATE SET
 thought=excluded.thought,answer=excluded.answer,tool=excluded.tool,tool_input=excluded.tool_input,observation=excluded.observation,
 tool_process_data=excluded.tool_process_data,message_files=excluded.message_files,tool_labels_str=excluded.tool_labels_str,tool_meta_str=excluded.tool_meta_str,
 message_token=excluded.message_token,message_unit_price=excluded.message_unit_price,message_price_unit=excluded.message_price_unit,
 answer_token=excluded.answer_token,answer_unit_price=excluded.answer_unit_price,answer_price_unit=excluded.answer_price_unit,
 tokens=excluded.tokens,total_price=excluded.total_price,currency=excluded.currency,latency=excluded.latency
WHERE t.message_id=excluded.message_id AND t.position=excluded.position
 AND t.created_by=excluded.created_by AND t.created_by_role=excluded.created_by_role
RETURNING created_at;
