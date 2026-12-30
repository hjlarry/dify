-- Both publication and grant issuance acquire the app before space epochs.
-- name: ShareGrantApp :one
SELECT id::text FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=sqlc.arg(app)::text::uuid AND status='normal' FOR SHARE;

-- name: LockBindingApp :one
SELECT id::text FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=sqlc.arg(app)::text::uuid AND status='normal'
 AND ((sqlc.arg(channel)::text='agent' AND mode='agent')
   OR (sqlc.arg(channel)::text='workflow' AND mode IN ('workflow','advanced-chat')))
FOR UPDATE;

-- name: LockAppSpaceBindings :many
SELECT control_space_id::text AS control,status FROM app_knowledge_fs_space_joins
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND join_type=sqlc.arg(channel)::text ORDER BY control_space_id FOR UPDATE;

-- name: AdvanceBindingEpoch :one
UPDATE knowledge_fs_authorization_revisions r
SET external_access_epoch=external_access_epoch+1,updated_at=CURRENT_TIMESTAMP
FROM knowledge_fs_control_spaces c
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.control_space_id=sqlc.arg(control)::text::uuid
 AND r.tenant_id=c.tenant_id AND c.id=r.control_space_id AND r.external_access_epoch<9007199254740991
RETURNING c.id::text AS id,coalesce(c.knowledge_space_id::text,'')::text AS remote,
 c.knowledge_space_revision,c.resource_version;

-- name: SaveAppSpaceBinding :execrows
INSERT INTO app_knowledge_fs_space_joins(tenant_id,app_id,control_space_id,join_type,created_by_account_id,status)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(control)::text::uuid,
 sqlc.arg(channel)::text,sqlc.arg(actor)::text::uuid,sqlc.arg(state)::text)
ON CONFLICT(tenant_id,app_id,control_space_id,join_type) DO UPDATE
SET status=excluded.status,revision=app_knowledge_fs_space_joins.revision+1,updated_at=CURRENT_TIMESTAMP,
 revoked_at=CASE WHEN excluded.status='revoked' THEN CURRENT_TIMESTAMP END,
 revoked_by_account_id=CASE WHEN excluded.status='revoked' THEN excluded.created_by_account_id END
WHERE app_knowledge_fs_space_joins.status<>excluded.status;

-- name: SpaceAppBindings :many
SELECT id::text AS id,app_id::text AS app_id,join_type,status,revision
FROM app_knowledge_fs_space_joins
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
 AND (sqlc.arg(channel)::text='' OR (app_id=nullif(sqlc.arg(app)::text,'')::uuid AND join_type=sqlc.arg(channel)::text))
ORDER BY app_id,join_type;

-- A publisher may hold the app lock while waiting for the workspace.
-- Access settings already hold the workspace exclusively. Check eligibility
-- here without waiting on the app. Grant issuance rechecks the live app.
-- name: EligibleSpaceBindingApp :one
SELECT id::text FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=sqlc.arg(app)::text::uuid AND status='normal'
 AND ((sqlc.arg(channel)::text='agent' AND mode IN ('agent','agent-chat'))
   OR (sqlc.arg(channel)::text='workflow' AND mode IN ('workflow','advanced-chat')));
