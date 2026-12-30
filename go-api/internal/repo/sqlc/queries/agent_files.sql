-- name: AgentFileTenant :one
SELECT EXISTS(SELECT 1 FROM tenants WHERE id=sqlc.arg(tenant)::text::uuid AND status='normal') AS allowed;

-- name: AgentEndUser :one
SELECT id::text FROM end_users
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND (id=nullif(sqlc.arg(known_id)::text,'')::uuid OR session_id=sqlc.arg(session)::text)
ORDER BY (id=nullif(sqlc.arg(known_id)::text,'')::uuid) DESC,created_at,id LIMIT 1;

-- name: NewAgentEndUser :one
INSERT INTO end_users(tenant_id,type,session_id,is_anonymous)
VALUES(sqlc.arg(tenant)::text::uuid,'service-api',sqlc.arg(session)::text,sqlc.arg(anonymous)::boolean)
RETURNING id::text;

-- name: AgentFileOwner :one
SELECT EXISTS(SELECT 1 FROM tenants t
 WHERE t.id=sqlc.arg(tenant)::text::uuid AND t.status='normal'
 AND ((sqlc.arg(actor_role)::text='account' AND EXISTS(
   SELECT 1 FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id
   WHERE j.tenant_id=t.id AND a.id=sqlc.arg(actor)::text::uuid AND a.status='active'))
  OR (sqlc.arg(actor_role)::text='end-user' AND EXISTS(
   SELECT 1 FROM end_users u WHERE u.tenant_id=t.id AND u.id=sqlc.arg(actor)::text::uuid)))
 AND (sqlc.arg(conversation)::text='' OR EXISTS(
   SELECT 1 FROM conversations c JOIN apps a ON a.id=c.app_id
   WHERE c.id=nullif(sqlc.arg(conversation)::text,'')::uuid AND a.tenant_id=t.id
     AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))))) AS allowed;

-- name: InsertGrantedToolFile :execrows
INSERT INTO tool_files(id,user_id,tenant_id,conversation_id,file_key,mimetype,name,size)
SELECT sqlc.arg(file_id)::text::uuid,sqlc.arg(actor)::text::uuid,t.id,nullif(sqlc.arg(conversation)::text,'')::uuid,
 sqlc.arg(object_key)::text,sqlc.arg(media)::text,sqlc.arg(filename)::text,sqlc.arg(size)::int
FROM tenants t
 WHERE t.id=sqlc.arg(tenant)::text::uuid AND t.status='normal'
 AND ((sqlc.arg(actor_role)::text='account' AND EXISTS(
   SELECT 1 FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id
   WHERE j.tenant_id=t.id AND a.id=sqlc.arg(actor)::text::uuid AND a.status='active'))
  OR (sqlc.arg(actor_role)::text='end-user' AND EXISTS(
   SELECT 1 FROM end_users u WHERE u.tenant_id=t.id AND u.id=sqlc.arg(actor)::text::uuid)))
 AND (sqlc.arg(conversation)::text='' OR EXISTS(
   SELECT 1 FROM conversations c JOIN apps a ON a.id=c.app_id
   WHERE c.id=nullif(sqlc.arg(conversation)::text,'')::uuid AND a.tenant_id=t.id
     AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))));
