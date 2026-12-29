-- name: LockEditableAgent :one
SELECT id::text FROM agents
WHERE id=sqlc.arg(agent)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND status='active' AND agent_kind='dify_agent'
FOR UPDATE;

-- name: LockAgentDraft :one
SELECT config_snapshot FROM agent_config_drafts
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id=sqlc.arg(agent)::text::uuid
 AND id=sqlc.arg(version)::text::uuid
 AND ((sqlc.arg(kind)::text='draft' AND draft_type='draft' AND account_id IS NULL)
 OR (sqlc.arg(kind)::text='build_draft' AND draft_type='debug_build' AND account_id=nullif(sqlc.arg(owner_id)::text,'')::uuid))
FOR UPDATE;

-- name: SaveEditedAgentDraft :execrows
UPDATE agent_config_drafts SET config_snapshot=sqlc.arg(config)::text,updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id=sqlc.arg(agent)::text::uuid
 AND id=sqlc.arg(version)::text::uuid;

-- name: LockConfigSources :many
WITH uploads AS (
 SELECT id,size,hash,mime_type,name FROM upload_files
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(upload_ids)::text[]::uuid[])
 ORDER BY id FOR SHARE
), tools AS (
 SELECT id,size,mimetype FROM tool_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid
  AND agent_run_id IS NULL AND id=ANY(sqlc.arg(tool_ids)::text[]::uuid[])
 ORDER BY id FOR SHARE
)
SELECT 'upload_file'::text AS kind,id::text AS id,size,hash,mime_type,name FROM uploads
UNION ALL
SELECT 'tool_file'::text,id::text,size,NULL::text,mimetype,''::text FROM tools;

-- name: ReviseManagedAgentDraft :exec
-- Legacy callers without a managed delegation scope keep their existing
-- revision. Reattaching an identical file is not a configuration change.
UPDATE composer_draft_revisions SET revision=gen_random_uuid()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND scope=sqlc.arg(scope)::text AND managed
 AND sqlc.arg(previous)::text::jsonb<>sqlc.arg(config)::text::jsonb;
