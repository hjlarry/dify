-- name: UnregisteredObjects :many
SELECT k.item::text AS object_key
FROM unnest(sqlc.arg(keys)::text[]) AS k(item)
WHERE NOT EXISTS (SELECT 1 FROM upload_files f WHERE f.key=k.item)
AND NOT EXISTS (SELECT 1 FROM tool_files f WHERE f.file_key=k.item)
AND NOT EXISTS (SELECT 1 FROM workflow_pauses p WHERE p.state_object_key=k.item)
ORDER BY k.item;

-- name: DanglingMessageFiles :many
SELECT f.id::text AS id,f.message_id::text AS message_id FROM message_files f
WHERE NOT EXISTS (SELECT 1 FROM messages m WHERE m.id=f.message_id) ORDER BY f.id;

-- name: DeleteDanglingMessageFiles :execrows
WITH doomed AS (
 SELECT f.id FROM message_files f JOIN jsonb_to_recordset(sqlc.arg(batch)::jsonb) AS b(id uuid,message_id uuid)
 ON f.id=b.id AND f.message_id=b.message_id
 WHERE NOT EXISTS (SELECT 1 FROM messages m WHERE m.id=f.message_id)
 ORDER BY f.id FOR UPDATE OF f SKIP LOCKED
)
DELETE FROM message_files f USING doomed WHERE f.id=doomed.id;

-- name: UploadMaintenancePage :many
SELECT u.id::text AS id,u.tenant_id::text AS tenant,u.key AS object_key,u.xmin::text AS revision
FROM upload_files u
WHERE (u.tenant_id,u.id)>(sqlc.arg(after_tenant)::text::uuid,sqlc.arg(after_file)::text::uuid)
ORDER BY u.tenant_id,u.id LIMIT 500;

-- name: LockMaintenanceUploads :many
SELECT u.id::text AS id,u.tenant_id::text AS tenant,u.key AS object_key,u.xmin::text AS revision
FROM upload_files u JOIN jsonb_to_recordset(sqlc.arg(batch)::jsonb) AS b(id uuid,revision text)
 ON u.id=b.id AND u.xmin::text=b.revision
WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY u.id FOR UPDATE OF u SKIP LOCKED;

-- name: MarkUploadsMigrated :execrows
UPDATE upload_files SET storage_type=sqlc.arg(destination)
WHERE storage_type=sqlc.arg(origin) AND key=ANY(sqlc.arg(keys)::text[]);
