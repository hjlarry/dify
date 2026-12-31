-- The cross-workspace feed is ordered by membership workspace, then the
-- workspace's last-modified order. Apply every visibility gate before the
-- window count, so neither a page nor its total reveals a denied app.
-- name: OpenApps :many
SELECT count(*) OVER()::bigint AS total, a.id::text AS id, a.name, a.description, a.mode, a.updated_at,
       t.id::text AS tenant, t.name AS workspace_name
FROM jsonb_to_recordset(sqlc.arg(workspaces)::jsonb) AS w(tenant uuid, unrestricted boolean, allowed text[])
JOIN tenants t ON t.id=w.tenant AND t.status<>'archive'
JOIN apps a ON a.tenant_id=t.id
WHERE a.status='normal' AND a.enable_api AND a.mode IN ('chat','agent-chat','advanced-chat','workflow')
 AND (sqlc.arg(account)::text='' OR EXISTS (
    SELECT 1 FROM tenant_account_joins j JOIN accounts u ON u.id=j.account_id
    WHERE j.tenant_id=t.id AND j.account_id=nullif(sqlc.arg(account)::text,'')::uuid AND u.status='active'))
 AND (w.unrestricted OR a.id::text=ANY(w.allowed) OR a.maintainer=nullif(sqlc.arg(account)::text,'')::uuid)
 AND (sqlc.arg(all_apps)::boolean OR a.id::text=ANY(sqlc.arg(bound)::text[]))
 AND ((sqlc.arg(exact_id)::text<>'' AND a.id=nullif(sqlc.arg(exact_id)::text,'')::uuid)
   OR (sqlc.arg(exact_id)::text='' AND NOT a.is_universal
    AND (sqlc.arg(mode)::text='' OR a.mode=sqlc.arg(mode)::text)
    AND (sqlc.arg(search)::text='' OR strpos(lower(a.name),lower(left(sqlc.arg(search)::text,30)))>0)))
ORDER BY t.created_at,t.id,a.updated_at DESC,a.id
LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint;

-- The Enterprise page establishes both IDs and their order. A stale or
-- inconsistent pair must not supply fields from a different workspace.
-- name: ExternalApps :many
SELECT a.id::text AS id,a.name,a.description,a.mode,a.updated_at,
 t.id::text AS tenant,t.name AS workspace_name
FROM jsonb_array_elements(sqlc.arg(page)::jsonb) WITH ORDINALITY AS ref(item,position)
JOIN tenants t ON t.id=(ref.item->>'tenantId')::uuid AND t.status<>'archive'
JOIN apps a ON a.id=(ref.item->>'appId')::uuid AND a.tenant_id=t.id
WHERE a.status='normal' AND a.enable_api AND a.mode IN ('chat','agent-chat','advanced-chat','workflow','agent')
 AND NOT EXISTS (SELECT 1 FROM go_hidden_agent_apps h WHERE h.tenant_id=a.tenant_id AND h.app_id=a.id)
ORDER BY ref.position;

-- name: PublicAppInfo :one
SELECT a.name,a.description,a.mode,u.name AS author_name,
 ARRAY(SELECT t.name::text FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id
        WHERE b.target_id=a.id AND b.tenant_id=a.tenant_id AND t.type='app'
        ORDER BY b.created_at,b.id)::text[] AS tags
FROM apps a LEFT JOIN accounts u ON u.id=a.created_by
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND a.enable_api AND a.status='normal'
 AND NOT EXISTS (SELECT 1 FROM go_hidden_agent_apps h WHERE h.tenant_id=a.tenant_id AND h.app_id=a.id);

-- name: OpenSettings :one
SELECT a.mode,a.enable_api,a.enable_site,a.api_rpm,a.api_rph,
 (CASE WHEN a.mode='agent' THEN (
    SELECT count(*) FROM api_tokens k WHERE k.type='app' AND k.app_id=a.id
      AND (k.tenant_id IS NULL OR k.tenant_id=a.tenant_id)
 ) ELSE 0 END)::bigint AS api_key_count,
 json_build_object('name',a.name,'description',a.description,'icon_type',a.icon_type,'icon',a.icon,
  'icon_background',a.icon_background,'max_active_requests',a.max_active_requests,
  'use_icon_as_answer_icon',a.use_icon_as_answer_icon,'role',g.role)::json AS info,
 json_build_object('title',s.title,'description',s.description,'icon_type',s.icon_type,'icon',s.icon,
  'icon_background',s.icon_background,'default_language',s.default_language,'copyright',s.copyright,
  'privacy_policy',s.privacy_policy,'custom_disclaimer',s.custom_disclaimer,'access_token',s.code,
  'show_workflow_steps',coalesce(s.show_workflow_steps,false),'chat_color_theme',s.chat_color_theme,
  'chat_color_theme_inverted',coalesce(s.chat_color_theme_inverted,false),
  'use_icon_as_answer_icon',coalesce(s.use_icon_as_answer_icon,false),'input_placeholder',s.input_placeholder)::json AS site,
 (a.mode<>'agent' OR EXISTS(
   SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
   AND r.current_snapshot_id=g.active_config_snapshot_id
   AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')
 ))::boolean AS access_ready
FROM apps a LEFT JOIN sites s ON s.app_id=a.id
LEFT JOIN agents g ON a.mode='agent' AND g.tenant_id=a.tenant_id AND g.app_id=a.id
 AND g.scope='roster' AND g.source IN ('agent_app','imported') AND g.status='active'
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.mode=sqlc.arg(mode)::text AND a.status='normal'
 AND NOT EXISTS (SELECT 1 FROM go_hidden_agent_apps h WHERE h.tenant_id=a.tenant_id AND h.app_id=a.id)
ORDER BY s.created_at,s.id LIMIT 1;

-- name: LockOpenAgent :one
SELECT g.id::text AS id FROM agents g
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.app_id=sqlc.arg(app)::text::uuid
 AND g.scope='roster' AND g.source IN ('agent_app','imported')
ORDER BY (g.status='active') DESC, g.id
LIMIT 1 FOR UPDATE;

-- name: SyncOpenAgentInfo :exec
UPDATE agents SET
 name=coalesce(sqlc.narg(name)::text,name),
 description=coalesce(sqlc.narg(description)::text,description),
 role=coalesce(sqlc.narg(role)::text,role),
 icon_type=coalesce(sqlc.narg(icon_type)::text,icon_type),
 icon=coalesce(sqlc.narg(icon)::text,icon),
 icon_background=coalesce(sqlc.narg(background)::text,icon_background),
 updated_by=sqlc.arg(account)::text::uuid,updated_at=now()
WHERE id=sqlc.arg(agent)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND tenant_id=sqlc.arg(tenant)::text::uuid AND status='active'
 AND scope='roster' AND source IN ('agent_app','imported');

-- name: RosterAgentApplication :one
SELECT a.id::text AS app FROM agents g
JOIN apps a ON a.id=g.app_id AND a.tenant_id=g.tenant_id AND a.mode='agent' AND a.status='normal'
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid
 AND g.scope='roster' AND g.source IN ('agent_app','imported') AND g.status='active';
