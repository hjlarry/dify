-- name: InsertAgentHome :exec
INSERT INTO agent_home_snapshots(id,tenant_id,agent_id,snapshot_ref)
VALUES(sqlc.arg(home)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(agent)::text::uuid,sqlc.arg(ref));

-- name: LockAgentPreviews :many
SELECT c.id::text AS conversation,c.app_id::text AS app,c.agent_workspace_binding_id::text AS binding
FROM conversations c JOIN agent_debug_conversations d ON c.app_id=d.app_id AND c.id=d.conversation_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.agent_id=sqlc.arg(agent)::text::uuid
 AND d.draft_type='draft' AND c.is_deleted=false
 AND (sqlc.arg(editor)::text='' OR (d.account_id=nullif(sqlc.arg(editor)::text,'')::uuid AND c.app_id=nullif(sqlc.arg(runtime_app)::text,'')::uuid
  AND c.from_source='console' AND c.from_account_id=d.account_id AND c.from_end_user_id IS NULL)) AND c.agent_workspace_binding_id IS NOT NULL
ORDER BY c.id FOR UPDATE OF c;

-- name: LockPreviewWorkspace :one
SELECT b.workspace_id::text AS workspace
FROM agent_workspace_bindings b JOIN agent_workspaces w
 ON b.workspace_id=w.id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid
 AND b.app_id=sqlc.arg(app)::text::uuid AND b.id=sqlc.arg(binding)::text::uuid AND b.status='active'
 AND w.owner_type='conversation' AND w.owner_id=sqlc.arg(conversation)::text::uuid
 AND w.owner_scope_key='root' AND w.status='active'
 AND b.base_home_snapshot_id IS NOT DISTINCT FROM nullif(sqlc.arg(home)::text,'')::uuid
 AND b.agent_config_version_id=sqlc.arg(draft)::text::uuid AND b.agent_config_version_kind='draft'
FOR UPDATE OF w,b;

-- name: ClearAgentPreview :execrows
UPDATE conversations SET agent_workspace_binding_id=NULL,updated_at=clock_timestamp()
WHERE id=sqlc.arg(conversation)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND agent_workspace_binding_id=sqlc.arg(binding)::text::uuid;
