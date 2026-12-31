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

-- name: LockChildConversation :one
SELECT coalesce(c.agent_workspace_binding_id::text,'')::text AS participant,
 (c.app_id=sqlc.arg(app)::text::uuid AND c.mode='agent' AND NOT c.is_deleted AND c.status='normal'
 AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL)))::boolean AS owned
FROM conversations c WHERE c.id=sqlc.arg(conversation)::text::uuid FOR UPDATE;

-- name: CreateChildConversation :execrows
INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_account_id,from_end_user_id)
VALUES(sqlc.arg(conversation)::text::uuid,sqlc.arg(app)::text::uuid,'agent',left(sqlc.arg(title)::text,255),'{}','normal',
 CASE WHEN sqlc.arg(actor_role)::text='account' THEN 'console' ELSE 'api' END,
 CASE WHEN sqlc.arg(actor_role)::text='account' THEN sqlc.arg(actor)::text::uuid END,
 CASE WHEN sqlc.arg(actor_role)::text='end-user' THEN sqlc.arg(actor)::text::uuid END)
ON CONFLICT (id) DO NOTHING;

-- name: ActiveAgentChild :one
-- The model gateway carries the run ID but never a dispatch token. A
-- continuing child must occupy the same generation of the context.
SELECT c.id::text AS id FROM agent_call_contexts x
JOIN agent_calls c ON c.tenant_id=x.tenant_id AND c.context_id=x.id
WHERE x.tenant_id=sqlc.arg(tenant)::text::uuid AND x.id=sqlc.arg(context_id)::text::uuid
 AND c.execution_ref IS NOT NULL AND (
 (c.id=x.active_call_id AND c.context_generation=x.generation AND c.status='running' AND c.terminal_at IS NULL)
 OR (sqlc.arg(report)::boolean AND c.terminal_at IS NOT NULL))
ORDER BY c.context_generation DESC LIMIT 1;

-- name: KnowledgeChildContext :many
-- The legacy dataset protocol predates child IDs. Never guess between
-- simultaneous runs with different input or snapshot grants.
SELECT x.id::text AS context_id,c.execution_ref::text AS native
FROM agent_call_contexts x JOIN agent_calls c ON c.tenant_id=x.tenant_id
 AND c.id=x.active_call_id AND c.context_id=x.id AND c.context_generation=x.generation
JOIN agents g ON g.id=x.target_id AND g.tenant_id=x.tenant_id AND g.status='active'
WHERE x.tenant_id=sqlc.arg(tenant)::text::uuid AND x.principal_id=sqlc.arg(actor)::text::uuid
 AND x.principal_kind='end_user' AND x.target_kind='dify'
 AND coalesce(g.app_id,g.backing_app_id)=sqlc.arg(app)::text::uuid AND c.status='running'
 AND c.execution_ref IS NOT NULL AND c.terminal_at IS NULL AND c.stop_requested_at IS NULL
LIMIT 2;
