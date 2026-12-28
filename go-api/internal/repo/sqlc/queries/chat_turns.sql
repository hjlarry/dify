-- name: OwnedConversation :one
SELECT c.id::text AS id,c.mode,c.name,c.inputs::text AS inputs,c.status,c.created_at,c.updated_at,
 coalesce(c.invoke_from,'')::text AS origin,(c.introduction IS NOT NULL)::boolean AS has_intro,
 coalesce(c.introduction,'')::text AS introduction,coalesce(c.app_model_config_id::text,'')::text AS model_config,
 coalesce(c.override_model_configs,'')::text AS overrides,coalesce(c.agent_workspace_binding_id::text,'')::text AS binding
FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL));

-- name: ChatParents :many
SELECT m.id::text AS id,coalesce(m.parent_message_id::text,'')::text AS parent_id
FROM messages m JOIN apps a ON a.id=m.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND m.app_id=sqlc.arg(app)::text::uuid
 AND m.conversation_id=sqlc.arg(conversation)::text::uuid AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
ORDER BY m.created_at DESC,m.id DESC;

-- name: LockChatApp :one
SELECT coalesce(a.max_active_requests,0)::int AS concurrency,coalesce(a.app_model_config_id::text,'')::text AS model_config
FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND a.status='normal' AND a.mode=sqlc.arg(mode_)::text
 AND ((sqlc.arg(actor_role)::text='end-user' AND EXISTS (
   SELECT 1 FROM end_users e WHERE e.tenant_id=a.tenant_id AND e.app_id=a.id AND e.id=sqlc.arg(actor)::text::uuid))
 OR (sqlc.arg(actor_role)::text='account' AND EXISTS (
   SELECT 1 FROM tenant_account_joins j JOIN accounts u ON u.id=j.account_id AND u.status='active'
   WHERE j.tenant_id=a.tenant_id AND j.account_id=sqlc.arg(actor)::text::uuid)))
FOR UPDATE OF a;

-- name: InsertChatConversation :execrows
INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_end_user_id,from_account_id,invoke_from,
 introduction,system_instruction,app_model_config_id,model_provider,model_id,override_model_configs,created_at,updated_at)
VALUES(sqlc.arg(conversation)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(mode_)::text,sqlc.arg(name_)::text,
 sqlc.arg(inputs)::text::json,'normal',sqlc.arg(source_)::text,nullif(sqlc.arg(end_user)::text,'')::uuid,nullif(sqlc.arg(account)::text,'')::uuid,
 sqlc.arg(origin)::text,sqlc.arg(introduction)::text,'',nullif(sqlc.arg(model_config)::text,'')::uuid,
 nullif(sqlc.arg(provider)::text,''),nullif(sqlc.arg(model_id)::text,''),nullif(sqlc.arg(overrides)::text,''),clock_timestamp(),clock_timestamp())
ON CONFLICT (id) DO NOTHING;

-- name: TouchOwnedConversation :execrows
UPDATE conversations c SET updated_at=clock_timestamp() FROM apps a
WHERE a.id=c.app_id AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.status='normal'
 AND c.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL));

-- name: InsertChatMessage :one
INSERT INTO messages(id,app_id,conversation_id,app_mode,workflow_run_id,parent_message_id,
 model_provider,model_id,override_model_configs,from_source,from_end_user_id,from_account_id,invoke_from,
 inputs,query,message,message_unit_price,message_price_unit,answer,answer_unit_price,answer_price_unit,total_price,currency,
 created_at,updated_at,agent_based)
VALUES(sqlc.arg(message_id)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(conversation)::text::uuid,
 sqlc.arg(mode_)::text,nullif(sqlc.arg(run_id)::text,'')::uuid,nullif(sqlc.arg(parent_id)::text,'')::uuid,
 nullif(sqlc.arg(provider)::text,''),nullif(sqlc.arg(model_id)::text,''),nullif(sqlc.arg(overrides)::text,''),
 sqlc.arg(source_)::text,nullif(sqlc.arg(end_user)::text,'')::uuid,nullif(sqlc.arg(account)::text,'')::uuid,sqlc.arg(origin)::text,
 sqlc.arg(inputs)::text::json,sqlc.arg(query_)::text,'""'::json,0,0,sqlc.arg(preset)::text,0,0,0,'USD',clock_timestamp(),clock_timestamp(),sqlc.arg(agent)::boolean)
RETURNING created_at;

-- name: LockChatUploads :many
SELECT u.id::text AS id FROM upload_files u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid
 AND u.id=ANY(sqlc.arg(files)::text[]::uuid[])
 AND ((sqlc.arg(actor_role)::text='account') OR (replace(u.created_by_role,'_','-')='end-user' AND u.created_by=sqlc.arg(actor)::text::uuid)
  OR (u.created_by_role='account' AND u.id=ANY(sqlc.arg(defaults_)::text[]::uuid[])))
ORDER BY u.id FOR SHARE;

-- name: LockChatToolFiles :many
SELECT f.id::text AS id FROM tool_files f WHERE f.tenant_id=sqlc.arg(tenant)::text::uuid
 AND f.agent_run_id IS NULL AND f.id=ANY(sqlc.arg(files)::text[]::uuid[]) AND (sqlc.arg(actor_role)::text='account' OR f.user_id=sqlc.arg(actor)::text::uuid)
ORDER BY f.id FOR SHARE;

-- name: InsertChatFile :exec
INSERT INTO message_files(id,message_id,type,transfer_method,url,upload_file_id,created_by_role,created_by,belongs_to)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(message_id)::text::uuid,sqlc.arg(kind)::text,sqlc.arg(transfer)::text,
 nullif(sqlc.arg(url)::text,''),nullif(sqlc.arg(file_id)::text,'')::uuid,sqlc.arg(actor_role)::text,sqlc.arg(actor)::text::uuid,sqlc.arg(side_)::text);
