-- OpenAPI account discovery preserves archived memberships. The Console
-- picker intentionally omits them.
-- name: OpenMemberships :many
SELECT t.id::text AS id, t.name, j.role, j.current, t.status, t.created_at
FROM tenant_account_joins j JOIN tenants t ON t.id=j.tenant_id
WHERE j.account_id=sqlc.arg(account)::text::uuid
ORDER BY t.created_at,t.id;

-- name: OpenWorkspace :one
SELECT t.id::text AS id,t.name,coalesce(j.role,'')::text AS role,coalesce(j.current,false)::boolean AS current,t.status,t.created_at
FROM tenants t LEFT JOIN tenant_account_joins j ON j.tenant_id=t.id AND j.account_id=sqlc.arg(account)::text::uuid
WHERE t.id=sqlc.arg(tenant)::text::uuid;

-- name: OpenKeyWorkspace :one
SELECT t.id::text AS id,t.name,t.status,t.created_at
FROM resource_access_tokens k JOIN tenants t ON t.id=k.tenant_id
WHERE k.id=sqlc.arg(credential)::text::uuid AND k.tenant_id=sqlc.arg(tenant)::text::uuid
FOR UPDATE OF k;

-- name: OpenKeyApps :many
SELECT a.id::text AS id, (a.status='normal' AND a.enable_api)::boolean AS enabled
FROM resource_access_tokens_relation r JOIN resource_access_tokens k ON k.id=r.token_id
JOIN apps a ON a.id=r.app_id AND a.tenant_id=k.tenant_id
WHERE k.id=sqlc.arg(credential)::text::uuid AND k.tenant_id=sqlc.arg(tenant)::text::uuid
AND r.resource_type='app'
ORDER BY a.id;

-- name: UseOpenKey :execrows
UPDATE resource_access_tokens SET last_used_at=now()
WHERE id=sqlc.arg(credential)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid;

-- Load runtime and permission coordinates together, even for an app with
-- its Service API switched off. A workspace admin may need to enable it.
-- name: OpenAppTarget :one
SELECT a.id::text AS app_id, a.tenant_id::text AS tenant_id, a.mode, a.name,
       coalesce(a.description,'')::text AS description, a.updated_at, a.enable_api, a.max_active_requests,
       coalesce(t.status,'')::text AS tenant_status,
       coalesce(a.workflow_id::text,'')::text AS workflow_id,
       coalesce(a.app_model_config_id::text,'')::text AS model_config_id,
       coalesce(g.id::text,'')::text AS agent_id,
       coalesce(CASE WHEN g.id IS NULL THEN a.maintainer::text WHEN g.status='active' THEN g.created_by::text END,'')::text AS owner_id
FROM apps a LEFT JOIN tenants t ON t.id=a.tenant_id
LEFT JOIN agents g ON a.mode='agent' AND g.tenant_id=a.tenant_id AND g.app_id=a.id
  AND g.scope='roster' AND g.source IN ('agent_app','imported')
WHERE a.id=sqlc.arg(app)::text::uuid AND a.status='normal'
AND NOT EXISTS(SELECT 1 FROM agents h WHERE h.tenant_id=a.tenant_id AND h.backing_app_id=a.id AND h.scope='workflow_only')
AND a.mode IN ('workflow','advanced-chat','agent-chat','chat','agent')
ORDER BY (g.status='active') DESC,g.id LIMIT 1;
