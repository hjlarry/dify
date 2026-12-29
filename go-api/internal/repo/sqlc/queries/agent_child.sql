-- name: LockChildAgent :one
SELECT coalesce(g.app_id::text,g.backing_app_id::text,'')::text AS app,coalesce(g.icon_type,'emoji')::text AS icon_type,
 coalesce(g.icon,'')::text AS icon
FROM agents g WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid
 AND g.status='active' AND g.agent_kind='dify_agent' AND g.scope='roster' FOR UPDATE;

-- name: CreateChildRuntimeApp :one
WITH created AS (
 INSERT INTO apps(id,tenant_id,name,description,mode,icon_type,icon,icon_background,enable_site,enable_api,
                  created_by,updated_by,maintainer,app_model_config_id)
 SELECT gen_random_uuid(),g.tenant_id,g.name,g.description,'agent',coalesce(g.icon_type,'emoji'),g.icon,g.icon_background,
 false,false,g.created_by,g.created_by,g.created_by,gen_random_uuid()
 FROM agents g WHERE g.id=sqlc.arg(agent)::text::uuid AND g.tenant_id=sqlc.arg(tenant)::text::uuid
  AND g.app_id IS NULL AND g.backing_app_id IS NULL AND g.status='active' AND g.agent_kind='dify_agent' AND g.scope='roster'
 RETURNING id,app_model_config_id,created_by
), configured AS (
 INSERT INTO app_model_configs(id,app_id,created_by,updated_by)
 SELECT a.app_model_config_id,a.id,a.created_by,a.created_by FROM created a RETURNING app_id
)
UPDATE agents g SET backing_app_id=m.app_id,updated_at=timezone('UTC',clock_timestamp())
FROM configured m WHERE g.id=sqlc.arg(agent)::text::uuid AND g.tenant_id=sqlc.arg(tenant)::text::uuid
 AND g.app_id IS NULL AND g.backing_app_id IS NULL RETURNING g.backing_app_id::text AS app;

-- name: LiveChildApp :one
SELECT a.id::text FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.mode='agent' AND a.status='normal' FOR SHARE;
