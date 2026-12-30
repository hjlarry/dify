-- name: SpaceQueryImagePreviews :many
SELECT id::text,name,size,COALESCE(mime_type,'')::text AS media
FROM upload_files
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND created_by=sqlc.arg(actor)::text::uuid
 AND created_by_role='account' AND id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: LockSpaceQueryImages :many
SELECT id::text AS id,size,COALESCE(mime_type,'')::text AS media
FROM upload_files
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND created_by=sqlc.arg(actor)::text::uuid
 AND created_by_role=sqlc.arg(role)::text AND id=ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY id FOR UPDATE;

-- name: UseSpaceQueryImages :execrows
UPDATE upload_files SET used=true,used_by=sqlc.arg(actor)::text::uuid,used_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND created_by=sqlc.arg(actor)::text::uuid
 AND created_by_role=sqlc.arg(role)::text AND id=ANY(sqlc.arg(ids)::text[]::uuid[]);
