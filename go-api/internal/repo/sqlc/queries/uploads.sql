-- name: CreateUpload :one
INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,mime_type,created_by_role,created_by,
     hash,used,used_by,used_at,source_url)
VALUES(sqlc.arg(file_id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(storage),sqlc.arg(object_key),
     sqlc.arg(name),sqlc.arg(size),sqlc.arg(extension),nullif(sqlc.arg(media)::text,''),sqlc.arg(role),sqlc.arg(actor)::text::uuid,
     nullif(sqlc.arg(digest)::text,''),sqlc.arg(used)::boolean,
     CASE WHEN sqlc.arg(used)::boolean THEN sqlc.arg(actor)::text::uuid END,
     CASE WHEN sqlc.arg(used)::boolean THEN now() END,sqlc.arg(source_url))
RETURNING created_at;

-- name: SignedUploadTenant :one
SELECT tenant_id::text FROM upload_files WHERE id=sqlc.arg(file_id)::text::uuid;

-- name: UploadByTenant :one
SELECT id::text AS id,tenant_id::text AS tenant,storage_type,key AS object_key,name,size,extension,coalesce(mime_type,'')::text AS media,
    created_by::text AS actor,created_by_role,created_at,used,coalesce(hash,'')::text AS digest,source_url
FROM upload_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(file_id)::text::uuid;

-- name: OwnDocumentUpload :one
UPDATE upload_files SET used=true,used_by=coalesce(used_by,sqlc.arg(actor)::text::uuid),used_at=coalesce(used_at,now())
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(file_id)::text::uuid AND created_by_role='account'
RETURNING name,extension,coalesce(hash,'')::text AS digest;

-- name: DiscardNewUpload :execrows
DELETE FROM upload_files f WHERE f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.id=sqlc.arg(file_id)::text::uuid
AND f.created_by=sqlc.arg(actor)::text::uuid AND f.key=sqlc.arg(object_key)
AND NOT EXISTS(SELECT 1 FROM documents d WHERE d.tenant_id=f.tenant_id AND (d.file_id=f.id::text OR strpos(d.data_source_info,f.id::text)>0))
AND NOT EXISTS(SELECT 1 FROM segment_attachment_bindings b WHERE b.tenant_id=f.tenant_id AND b.attachment_id=f.id);

-- name: SignedToolTenant :one
SELECT tenant_id::text FROM tool_files WHERE id=sqlc.arg(file_id)::text::uuid;

-- name: ToolFileByTenant :one
SELECT id::text AS id,user_id::text AS actor,coalesce(conversation_id::text,'')::text AS conversation,
    coalesce(agent_run_id::text,'')::text AS agent_run,file_key,mimetype,coalesce(original_url,'')::text AS source_url,name,size
FROM tool_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(file_id)::text::uuid;

-- name: ContentFileGrants :one
SELECT ARRAY(SELECT u.id::text FROM upload_files u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid AND u.id=ANY(sqlc.arg(uploads)::text[]::uuid[]))::text[] AS uploads,
       ARRAY(SELECT t.id::text FROM tool_files t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.id=ANY(sqlc.arg(tools)::text[]::uuid[]))::text[] AS tools;
