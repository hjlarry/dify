-- name: GetAppKey :one
SELECT k.id::text AS credential_id, k.app_id::text AS app_id,
       coalesce(k.tenant_id::text,'')::text AS tenant_id
FROM api_tokens k WHERE k.token=$1 AND k.type='app' AND k.app_id IS NOT NULL;

-- name: GetResourceKey :one
SELECT id::text AS credential_id, tenant_id::text AS tenant_id FROM resource_access_tokens
WHERE token=$1;

-- name: GrantedApps :many
SELECT r.app_id::text AS app_id
FROM resource_access_tokens_relation r
JOIN resource_access_tokens k ON k.id=r.token_id
WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.id=sqlc.arg(credential)::text::uuid
AND r.resource_type='app' AND r.app_id IS NOT NULL
AND (sqlc.arg(requested)::text='' OR r.app_id::text=sqlc.arg(requested)::text)
LIMIT 2;

-- name: GetAPIApp :one
SELECT a.id::text AS app_id, a.tenant_id::text AS tenant_id, a.mode, a.name,
       a.status, a.enable_api, coalesce(t.status,'')::text AS tenant_status, a.max_active_requests,
       coalesce(a.workflow_id::text,'')::text AS workflow_id,
       coalesce(a.app_model_config_id::text,'')::text AS model_config_id
FROM apps a LEFT JOIN tenants t ON t.id=a.tenant_id
WHERE a.id=sqlc.arg(app)::text::uuid AND (sqlc.arg(tenant)::text='' OR a.tenant_id=nullif(sqlc.arg(tenant)::text,'')::uuid);

-- name: FindAPIOwner :one
SELECT a.id::text FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.role='owner' AND a.status='active'
ORDER BY j.created_at LIMIT 1;

-- name: TouchAppKey :exec
UPDATE api_tokens SET last_used_at=now()
WHERE id=sqlc.arg(credential)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND type='app'
AND (tenant_id IS NULL OR tenant_id=sqlc.arg(tenant)::text::uuid)
AND (last_used_at IS NULL OR last_used_at < now()-interval '1 minute');

-- name: TouchResourceKey :exec
UPDATE resource_access_tokens SET last_used_at=now()
WHERE id=sqlc.arg(credential)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
AND (last_used_at IS NULL OR last_used_at < now()-interval '1 minute');

-- name: LockEndUser :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(scope)::text, 0));

-- name: FindAppSessionUser :one
SELECT id::text, type FROM end_users
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
AND session_id=sqlc.arg(session)::text AND account_id IS NULL AND type<>'app-deploy'
AND (sqlc.arg(kind)::text<>'mcp' OR type='mcp')
AND EXISTS (SELECT 1 FROM apps a WHERE a.id=end_users.app_id AND a.tenant_id=end_users.tenant_id AND a.status='normal')
ORDER BY (type=sqlc.arg(kind)::text) DESC, created_at, id LIMIT 1 FOR UPDATE;

-- name: UpgradeAppSessionUser :exec
UPDATE end_users SET type=sqlc.arg(kind)::text,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
AND id=sqlc.arg(end_user)::text::uuid AND account_id IS NULL AND type<>'app-deploy';

-- name: CreateAppSessionUser :one
INSERT INTO end_users(tenant_id,app_id,type,session_id,external_user_id,is_anonymous,name)
SELECT a.tenant_id,a.id,sqlc.arg(kind)::text,sqlc.arg(session)::text,
 CASE WHEN sqlc.arg(kind)::text='mcp' THEN NULL ELSE sqlc.arg(session)::text END,sqlc.arg(anonymous)::boolean,nullif(sqlc.arg(client_name)::text,'')
FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.status='normal'
RETURNING id::text;

-- name: ServicePublication :one
SELECT graph FROM workflows WHERE id=sqlc.arg(workflow)::text::uuid
AND tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND version<>'draft';

-- name: ServiceEndUser :one
SELECT id::text AS id,tenant_id::text AS tenant_id,app_id::text AS app_id,
       type,external_user_id,name,is_anonymous,session_id,created_at,updated_at
FROM end_users
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND id=sqlc.arg(end_user)::text::uuid;

-- name: FlushTokenUsage :exec
UPDATE api_tokens AS k SET last_used_at=activity.used_at
FROM jsonb_to_recordset(sqlc.arg(entries)::jsonb) AS activity(scope text,token text,used_at timestamp)
WHERE k.token=activity.token AND k.type=activity.scope
  AND (k.last_used_at IS NULL OR k.last_used_at<activity.used_at);
