-- name: DirectModelConfig :one
SELECT m.id::text AS id,to_jsonb(m)::jsonb AS config
FROM apps a JOIN app_model_configs m ON m.app_id=a.id
 AND m.id=coalesce(nullif(sqlc.arg(pinned)::text,'')::uuid,a.app_model_config_id)
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.mode=sqlc.arg(mode_)::text AND a.status='normal';

-- name: CheckDirectPin :one
SELECT f.id::text AS id FROM app_model_configs f JOIN apps a ON f.app_id=a.id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND f.id=sqlc.arg(config)::text::uuid
 AND (sqlc.arg(fresh)::boolean OR EXISTS (SELECT 1 FROM conversations c WHERE c.id=sqlc.arg(conversation)::text::uuid
   AND c.app_id=a.id AND c.app_model_config_id=f.id AND NOT c.is_deleted))
FOR SHARE OF f;

-- name: ExpireMessageTasks :exec
WITH expired AS (
 DELETE FROM go_message_tasks t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid
 AND t.expires_at<=clock_timestamp() RETURNING t.message_id,t.app_id,t.tenant_id
)
UPDATE messages m SET status='error',error='Generation interrupted.',updated_at=clock_timestamp()
FROM expired e JOIN apps a ON a.id=e.app_id AND a.tenant_id=e.tenant_id
WHERE m.id=e.message_id AND m.app_id=e.app_id;

-- name: DirectCount :one
SELECT count(*) FROM go_message_tasks t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid;

-- name: CreateMessageTask :exec
INSERT INTO go_message_tasks(task_id,tenant_id,app_id,message_id,expires_at)
VALUES(sqlc.arg(task)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,
 sqlc.arg(message_id)::text::uuid,clock_timestamp()+interval '1 minute');

-- name: StopMessageTask :execrows
UPDATE go_message_tasks t SET stopping=true FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid AND t.task_id=sqlc.arg(task)::text::uuid
 AND t.message_id=m.id AND m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND t.expires_at>clock_timestamp() AND m.invoke_from=sqlc.arg(origin)::text
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL));

-- name: RenewMessageTask :one
UPDATE go_message_tasks t SET expires_at=clock_timestamp()+interval '1 minute'
FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid AND t.task_id=sqlc.arg(task)::text::uuid
 AND t.expires_at>clock_timestamp() AND t.message_id=m.id AND m.id=sqlc.arg(message_id)::text::uuid
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
RETURNING t.stopping;

-- name: ConsumeMessageTask :one
DELETE FROM go_message_tasks t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid AND t.task_id=sqlc.arg(task)::text::uuid
 AND t.expires_at>clock_timestamp() AND t.message_id=sqlc.arg(message_id)::text::uuid
RETURNING t.stopping;

-- name: FinishDirectMessage :execrows
UPDATE messages m SET answer=sqlc.arg(answer_)::text,message=sqlc.arg(prompt_)::text::json,updated_at=clock_timestamp(),
 status=sqlc.arg(status_)::text,error=nullif(sqlc.arg(failure)::text,''),
 message_tokens=sqlc.arg(prompt_tokens)::int,answer_tokens=sqlc.arg(completion_tokens)::int,
 message_unit_price=sqlc.arg(prompt_unit_price)::text::numeric,message_price_unit=sqlc.arg(prompt_price_unit)::text::numeric,
 answer_unit_price=sqlc.arg(completion_unit_price)::text::numeric,answer_price_unit=sqlc.arg(completion_price_unit)::text::numeric,
 total_price=CASE WHEN round(sqlc.arg(total_price)::text::numeric,7)<1000 THEN sqlc.arg(total_price)::text::numeric END,
 currency=sqlc.arg(currency)::text,provider_response_latency=sqlc.arg(elapsed)::double precision,
 message_metadata=(coalesce(nullif(m.message_metadata,''),'{}')::jsonb||sqlc.arg(metadata)::text::jsonb)::text
FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE m.id=sqlc.arg(message_id)::text::uuid AND m.workflow_run_id IS NULL AND c.app_id=m.app_id AND c.id=m.conversation_id
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL));

-- name: MessageStopping :one
SELECT t.stopping FROM go_message_tasks t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid AND t.task_id=sqlc.arg(task)::text::uuid
 AND t.message_id=sqlc.arg(message_id)::text::uuid AND t.expires_at>clock_timestamp();
