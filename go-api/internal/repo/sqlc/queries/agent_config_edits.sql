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
