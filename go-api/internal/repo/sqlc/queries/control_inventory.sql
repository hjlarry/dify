-- name: StartControlInventory :execrows
INSERT INTO knowledge_fs_workspace_cutover_ledgers
 (id,tenant_id,phase,source_revision_watermark,applied_revision_watermark,source_task_watermark,applied_task_watermark)
VALUES(gen_random_uuid(),sqlc.arg(tenant)::text::uuid,'inventory',sqlc.arg(revision)::json,sqlc.arg(revision)::json,sqlc.arg(tasks)::bigint,sqlc.arg(tasks)::bigint)
ON CONFLICT(tenant_id) DO NOTHING;

-- name: LockControlInventory :one
SELECT id::text,phase,cas_version,source_revision_watermark,source_task_watermark
FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=sqlc.arg(tenant)::text::uuid FOR UPDATE;
