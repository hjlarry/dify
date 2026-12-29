-- name: LockAgentEditor :one
SELECT g.scope,g.source,g.name,coalesce(g.app_id::text,'')::text AS owner_app,coalesce(g.backing_app_id::text,'')::text AS backing,
 coalesce(g.workflow_id::text,'')::text AS workflow,coalesce(g.workflow_node_id,'')::text AS node,
 coalesce(g.created_by::text,'')::text AS creator,coalesce(g.backing_app_id::text,g.app_id::text,'')::text AS app,
 coalesce(g.active_config_snapshot_id::text,'')::text AS version_id,
 coalesce(g.updated_by::text,g.created_by::text,'')::text AS editor,
 coalesce(v.config_snapshot,'')::text AS config,coalesce(v.home_snapshot_id::text,'')::text AS home
FROM agents g LEFT JOIN agent_config_snapshots v
 ON v.tenant_id=g.tenant_id AND v.agent_id=g.id AND v.id=g.active_config_snapshot_id
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid
 AND g.status='active' AND g.agent_kind='dify_agent'
FOR UPDATE OF g;

-- name: EditorDraft :one
SELECT id::text AS id,config_snapshot,coalesce(base_snapshot_id::text,'')::text AS base,
 coalesce(home_snapshot_id::text,'')::text AS home,coalesce(agent_workspace_binding_id::text,'')::text AS binding,
 json_build_object('id',id,'agent_id',agent_id,'draft_type',draft_type,'account_id',account_id,
 'base_snapshot_id',base_snapshot_id,'created_by',created_by,'updated_by',updated_by,
 'created_at',floor(extract(epoch FROM created_at))::bigint,
 'updated_at',floor(extract(epoch FROM updated_at))::bigint)::text AS summary
FROM agent_config_drafts WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id=sqlc.arg(agent)::text::uuid
 AND draft_owner_key=sqlc.arg(owner_id)::text
 AND ((sqlc.arg(owner_id)::text='' AND draft_type='draft' AND account_id IS NULL)
 OR (draft_type='debug_build' AND account_id=nullif(sqlc.arg(owner_id)::text,'')::uuid))
FOR UPDATE;

-- name: WriteEditorDraft :execrows
INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,account_id,draft_owner_key,
 base_snapshot_id,config_snapshot,home_snapshot_id,agent_workspace_binding_id,created_by,updated_by)
VALUES(sqlc.arg(draft)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(agent)::text::uuid,
 CASE WHEN sqlc.arg(owner_id)::text='' THEN 'draft' ELSE 'debug_build' END,
 nullif(sqlc.arg(owner_id)::text,'')::uuid,sqlc.arg(owner_id)::text,
 nullif(sqlc.arg(base)::text,'')::uuid,sqlc.arg(config)::text,
 nullif(sqlc.arg(home)::text,'')::uuid,nullif(sqlc.arg(binding)::text,'')::uuid,
 sqlc.arg(actor)::text::uuid,sqlc.arg(actor)::text::uuid)
ON CONFLICT (id) DO UPDATE SET base_snapshot_id=excluded.base_snapshot_id,config_snapshot=excluded.config_snapshot,
 home_snapshot_id=excluded.home_snapshot_id,agent_workspace_binding_id=excluded.agent_workspace_binding_id,
 updated_by=excluded.updated_by,updated_at=clock_timestamp()
WHERE agent_config_drafts.tenant_id=excluded.tenant_id AND agent_config_drafts.agent_id=excluded.agent_id
 AND agent_config_drafts.draft_type=excluded.draft_type AND agent_config_drafts.draft_owner_key=excluded.draft_owner_key
 AND agent_config_drafts.account_id IS NOT DISTINCT FROM excluded.account_id;

-- name: DropEditorBuild :exec
DELETE FROM agent_config_drafts WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id=sqlc.arg(agent)::text::uuid
 AND id=sqlc.arg(draft)::text::uuid AND draft_type='debug_build' AND account_id=sqlc.arg(account)::text::uuid;

-- name: DetachEditorBuild :exec
UPDATE agent_config_drafts SET agent_workspace_binding_id=NULL,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id=sqlc.arg(agent)::text::uuid
 AND id=sqlc.arg(draft)::text::uuid AND draft_type='debug_build' AND account_id=sqlc.arg(account)::text::uuid;

-- name: LockBuildSandbox :one
SELECT b.workspace_id::text AS workspace,b.backend_binding_ref,w.backend_workspace_ref
FROM agent_workspace_bindings b JOIN agent_workspaces w
 ON b.workspace_id=w.id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid
 AND b.app_id=sqlc.arg(app)::text::uuid AND b.id=sqlc.arg(binding)::text::uuid AND b.status='active'
 AND w.owner_type='build_draft' AND w.owner_id=sqlc.arg(draft)::text::uuid AND w.owner_scope_key='root' AND w.status='active'
 AND (sqlc.arg(refresh)::boolean OR (b.base_home_snapshot_id IS NOT DISTINCT FROM nullif(sqlc.arg(home)::text,'')::uuid
 AND b.agent_config_version_id=sqlc.arg(draft)::text::uuid AND b.agent_config_version_kind='build_draft'))
FOR UPDATE OF w,b;

-- name: RetireBuildSandbox :execrows
UPDATE agent_workspace_bindings SET status='retired',retired_at=now(),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(binding)::text::uuid AND status='active';

-- name: EditorToolApps :many
SELECT id::text FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(apps)::text[]::uuid[])
ORDER BY id FOR SHARE;
