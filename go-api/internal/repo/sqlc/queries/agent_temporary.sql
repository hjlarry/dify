-- name: LockTemporaryConversation :one
SELECT c.id::text FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE c.id=sqlc.arg(conversation)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid
 AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND NOT c.is_deleted FOR UPDATE OF c;

-- name: LockTemporaryDebugApp :one
SELECT id::text FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(app)::text::uuid FOR UPDATE;

-- name: LockTemporaryParticipant :one
SELECT b.id::text FROM agent_workspaces w JOIN agent_workspace_bindings b ON b.workspace_id=w.id
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND w.owner_type='agent_call_context' AND w.owner_scope_key='root' AND w.owner_id=sqlc.arg(context_id)::text::uuid
 AND w.status='active' AND w.active_guard=1 AND b.tenant_id=w.tenant_id AND b.app_id=w.app_id
 AND b.status='active' AND b.agent_id=sqlc.arg(agent)::text::uuid
 AND b.agent_config_version_kind='snapshot' AND b.base_home_snapshot_id IS NULL
 AND b.agent_config_version_id=sqlc.arg(snapshot)::text::uuid FOR UPDATE OF w,b;

-- name: MarkTemporaryCheckpoint :execrows
UPDATE agent_call_contexts SET last_checkpoint_call_id=sqlc.arg(call_id)::text::uuid, native_checkpoint_fingerprint=sqlc.arg(fingerprint)
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(context_id)::text::uuid
 AND target_kind='temporary' AND generation=sqlc.arg(generation) AND active_call_id=sqlc.arg(call_id)::text::uuid;
