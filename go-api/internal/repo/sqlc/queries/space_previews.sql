-- name: SpaceQueryImagePreviews :many
SELECT id::text,name,size,COALESCE(mime_type,'')::text AS media
FROM upload_files
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND created_by=sqlc.arg(actor)::text::uuid
 AND created_by_role='account' AND id=ANY(sqlc.arg(ids)::text[]::uuid[]);
