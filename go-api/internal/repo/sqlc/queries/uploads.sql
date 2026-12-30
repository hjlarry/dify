-- name: CreateUpload :one
INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,mime_type,created_by_role,created_by,
     hash,used,used_by,used_at,source_url)
SELECT sqlc.arg(file_id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(storage),sqlc.arg(object_key),
     sqlc.arg(name),sqlc.arg(size),sqlc.arg(extension),nullif(sqlc.arg(media)::text,''),sqlc.arg(role)::text,sqlc.arg(actor)::text::uuid,
     nullif(sqlc.arg(digest)::text,''),sqlc.arg(used)::boolean,
     CASE WHEN sqlc.arg(used)::boolean THEN sqlc.arg(actor)::text::uuid END,
     CASE WHEN sqlc.arg(used)::boolean THEN now() END,sqlc.arg(source_url)::text
WHERE sqlc.arg(role)::text='account' OR (sqlc.arg(role)::text='dataset_api_key' AND EXISTS (
  SELECT 1 FROM api_tokens k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.type='dataset'
    AND k.id=sqlc.arg(actor)::text::uuid FOR SHARE))
 OR (sqlc.arg(role)::text='end_user' AND EXISTS (
  SELECT 1 FROM apps a JOIN end_users e ON e.tenant_id=a.tenant_id AND e.app_id=a.id
  WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=nullif(sqlc.arg(owner_app)::text,'')::uuid
    AND a.status='normal' AND e.id=sqlc.arg(actor)::text::uuid))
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
AND NOT EXISTS(SELECT 1 FROM segment_attachment_bindings b WHERE b.tenant_id=f.tenant_id AND b.attachment_id=f.id)
AND NOT EXISTS(SELECT 1 FROM human_input_form_upload_files h WHERE h.tenant_id=f.tenant_id AND h.upload_file_id=f.id)
AND NOT EXISTS(SELECT 1 FROM knowledge_fs_staged_uploads s WHERE s.tenant_id=f.tenant_id AND s.upload_file_id=f.id);

-- name: SignedToolTenant :one
SELECT tenant_id::text FROM tool_files WHERE id=sqlc.arg(file_id)::text::uuid;

-- name: ToolFileByTenant :one
SELECT id::text AS id,user_id::text AS actor,coalesce(conversation_id::text,'')::text AS conversation,
    coalesce(agent_run_id::text,'')::text AS agent_run,file_key,mimetype,coalesce(original_url,'')::text AS source_url,name,size
FROM tool_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(file_id)::text::uuid;

-- name: ContentFileGrants :one
SELECT ARRAY(SELECT u.id::text FROM upload_files u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid AND u.id=ANY(sqlc.arg(uploads)::text[]::uuid[]))::text[] AS uploads,
       ARRAY(SELECT t.id::text FROM tool_files t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.id=ANY(sqlc.arg(tools)::text[]::uuid[]))::text[] AS tools;

-- name: MessageUpload :one
-- Only release metadata for an upload referenced by this application's
-- messages. Keep an inaccessible reference distinct from an absent one.
WITH ref AS (
 SELECT m.app_id FROM message_files f
 LEFT JOIN messages m ON m.id=f.message_id
 WHERE f.upload_file_id=sqlc.arg(file_id)::text::uuid
 ORDER BY CASE WHEN m.app_id=sqlc.arg(app)::text::uuid THEN 0 ELSE 1 END,f.id LIMIT 1
)
SELECT CASE WHEN a.id IS NULL THEN 'denied'
            WHEN u.id IS NOT NULL THEN 'ok'
            WHEN EXISTS(SELECT 1 FROM upload_files WHERE id=sqlc.arg(file_id)::text::uuid) THEN 'denied'
            ELSE 'missing' END::text AS access,
 coalesce(u.key,'')::text AS object_key,coalesce(u.name,'')::text AS name,
 coalesce(u.extension,'')::text AS extension,coalesce(u.mime_type,'')::text AS media,coalesce(u.size,0)::int AS size
FROM ref
LEFT JOIN apps a ON a.id=ref.app_id AND a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
LEFT JOIN upload_files u ON u.id=sqlc.arg(file_id)::text::uuid AND u.tenant_id=a.tenant_id;

-- name: WorkspaceLogoConfig :one
SELECT coalesce(custom_config,'')::text FROM tenants WHERE id=sqlc.arg(tenant)::text::uuid AND status<>'archive';
