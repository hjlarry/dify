-- name: ClassicRevision :one
SELECT a.mode,coalesce(a.app_model_config_id::text,'')::text AS config_id,coalesce(m.agent_mode,'{}')::text AS agent_mode
FROM apps a LEFT JOIN app_model_configs m ON m.app_id=a.id AND m.id=a.app_model_config_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.status='normal'
 AND a.mode IN ('chat','agent-chat')
 AND NOT EXISTS (SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.backing_app_id=a.id AND g.scope='workflow_only');

-- name: LockClassicDatasets :many
SELECT d.id::text AS id FROM datasets d WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid
 AND d.id=ANY(sqlc.arg(ids)::text[]::uuid[]) ORDER BY d.id FOR KEY SHARE;

-- name: SyncClassicDatasets :exec
WITH owned AS (
 SELECT a.id FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
), chosen AS (
 SELECT d.id FROM datasets d WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=ANY(sqlc.arg(ids)::text[]::uuid[])
), removed AS (
 DELETE FROM app_dataset_joins j USING owned a WHERE j.app_id=a.id AND NOT EXISTS (SELECT 1 FROM chosen d WHERE d.id=j.dataset_id)
)
INSERT INTO app_dataset_joins(app_id,dataset_id)
SELECT a.id,d.id FROM owned a CROSS JOIN chosen d
WHERE NOT EXISTS (SELECT 1 FROM app_dataset_joins j WHERE j.app_id=a.id AND j.dataset_id=d.id);

-- name: PromoteClassicAgent :execrows
UPDATE apps SET mode='agent-chat'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(app)::text::uuid AND mode='chat';
