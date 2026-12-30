-- name: StageSpaceUpload :one
INSERT INTO knowledge_fs_staged_uploads(id,tenant_id,account_id,upload_file_id,file_name,content_type,size_bytes,
 checksum_sha256_base64,expires_at)
SELECT sqlc.arg(stage)::text::uuid,f.tenant_id,f.created_by,f.id,f.name,f.mime_type,f.size,sqlc.arg(checksum),
 (now() AT TIME ZONE 'UTC') + interval '24 hours'
FROM upload_files f WHERE f.id=sqlc.arg(file_id)::text::uuid AND f.tenant_id=sqlc.arg(tenant)::text::uuid
 AND f.created_by=sqlc.arg(actor)::text::uuid AND f.created_by_role='account' AND NOT f.used
 AND f.key=sqlc.arg(object_key) AND f.mime_type IS NOT NULL
RETURNING expires_at;

-- name: LockStagedUpload :one
SELECT s.status, s.row_version, s.file_name,s.content_type,s.size_bytes,s.checksum_sha256_base64,s.expires_at,
 s.upload_file_id::text AS file_id,
 COALESCE(f.key,'')::text AS object_key, COALESCE(s.control_space_id::text,'')::text AS control,
 COALESCE(s.knowledge_space_id::text,'')::text AS remote, COALESCE(s.upload_session_id::text,'')::text AS session_id,
 COALESCE(s.document_asset_id::text,'')::text AS asset, COALESCE(s.compilation_job_id::text,'')::text AS job,
 (s.expires_at <= (now() AT TIME ZONE 'UTC'))::boolean AS expired
FROM knowledge_fs_staged_uploads s LEFT JOIN upload_files f ON f.id=s.upload_file_id AND f.tenant_id=s.tenant_id
 AND f.created_by=s.account_id AND f.created_by_role='account' AND f.size=s.size_bytes
WHERE s.id=sqlc.arg(stage)::text::uuid AND s.tenant_id=sqlc.arg(tenant)::text::uuid
 AND s.account_id=sqlc.arg(actor)::text::uuid FOR UPDATE OF s;

-- name: SetStageStatus :execrows
UPDATE knowledge_fs_staged_uploads
SET status=sqlc.arg(next_status),control_space_id=COALESCE(control_space_id,NULLIF(sqlc.arg(control)::text,'')::uuid),
 last_error_code=NULLIF(sqlc.arg(reason)::text,''),row_version=row_version+1,updated_at=now()
WHERE id=sqlc.arg(stage)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND account_id=sqlc.arg(actor)::text::uuid
 AND row_version=sqlc.arg(version) AND status IN ('uploaded','claiming','failed')
 AND (sqlc.arg(next_status)::text<>'claiming' OR EXISTS(
   SELECT 1 FROM knowledge_fs_control_spaces c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
   AND c.id=NULLIF(sqlc.arg(control)::text,'')::uuid AND c.state='active' AND c.knowledge_space_id IS NOT NULL
 ));

-- name: PrepareStageSession :one
UPDATE knowledge_fs_staged_uploads AS s SET knowledge_space_id=c.knowledge_space_id,
 upload_session_id=sqlc.arg(session_id)::text::uuid,row_version=s.row_version+1,updated_at=now()
FROM knowledge_fs_control_spaces c
WHERE s.id=sqlc.arg(stage)::text::uuid AND s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.account_id=sqlc.arg(actor)::text::uuid
 AND s.control_space_id=sqlc.arg(control)::text::uuid AND s.row_version=sqlc.arg(version)
 AND s.status='claiming' AND s.upload_session_id IS NULL
 AND c.id=s.control_space_id AND c.tenant_id=s.tenant_id AND c.state='active'
 AND c.knowledge_space_id=sqlc.arg(remote)::text::uuid
RETURNING s.row_version;

-- name: CompleteStagedUpload :execrows
WITH claimed AS (
 UPDATE knowledge_fs_staged_uploads s SET status='claimed',last_error_code=NULL,claimed_at=now(),updated_at=now(),
 row_version=row_version+1, document_asset_id=sqlc.arg(asset)::text::uuid,compilation_job_id=sqlc.arg(job)::text::uuid
 WHERE s.id=sqlc.arg(stage)::text::uuid AND s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.account_id=sqlc.arg(actor)::text::uuid
 AND s.control_space_id=sqlc.arg(control)::text::uuid AND s.upload_session_id=sqlc.arg(session_id)::text::uuid
 AND s.knowledge_space_id=sqlc.arg(remote)::text::uuid AND s.status='claiming' AND s.row_version=sqlc.arg(version)
 RETURNING s.upload_file_id,s.tenant_id,s.account_id
)
UPDATE upload_files f SET used=true,used_by=c.account_id,used_at=now() FROM claimed c
WHERE f.id=c.upload_file_id AND f.tenant_id=c.tenant_id AND f.created_by=c.account_id AND f.created_by_role='account';

-- name: ExpireStagedUploads :many
WITH due AS (
 SELECT s.id FROM knowledge_fs_staged_uploads s WHERE s.status IN ('uploaded','failed')
 AND s.upload_session_id IS NULL AND s.expires_at <= (now() AT TIME ZONE 'UTC')
 ORDER BY s.expires_at,s.id LIMIT sqlc.arg(batch_size) FOR UPDATE OF s SKIP LOCKED
)
UPDATE knowledge_fs_staged_uploads s SET status='expired',row_version=row_version+1,updated_at=now(),
 last_error_code=CASE WHEN EXISTS(SELECT 1 FROM upload_files f WHERE f.id=s.upload_file_id AND f.tenant_id=s.tenant_id
 AND f.created_by=s.account_id AND f.created_by_role='account') THEN 'file_release_pending' END
FROM due WHERE s.id=due.id RETURNING s.id::text;

-- name: StagedFilesToRelease :many
SELECT s.id::text AS stage,s.tenant_id::text AS tenant,f.key AS object_key
FROM knowledge_fs_staged_uploads s JOIN upload_files f ON f.id=s.upload_file_id
 AND f.tenant_id=s.tenant_id AND f.created_by=s.account_id AND f.created_by_role='account'
WHERE s.status IN ('aborted','expired') AND s.upload_session_id IS NULL AND s.last_error_code='file_release_pending'
 AND (s.id=ANY(sqlc.arg(fresh)::text[]::uuid[]) OR s.expires_at > (now() AT TIME ZONE 'UTC') - interval '7 days')
ORDER BY (s.id=ANY(sqlc.arg(fresh)::text[]::uuid[])) DESC,s.expires_at,s.id LIMIT sqlc.arg(batch_size);

-- name: ClearStageReleases :exec
UPDATE knowledge_fs_staged_uploads SET last_error_code=NULL, updated_at=now()
WHERE status IN ('aborted','expired') AND upload_session_id IS NULL AND last_error_code='file_release_pending'
 AND id=ANY(sqlc.arg(stages)::text[]::uuid[]);
