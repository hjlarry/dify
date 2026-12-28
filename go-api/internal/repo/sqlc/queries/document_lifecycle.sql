-- name: LockDocuments :many
SELECT id::text AS id,name,enabled,archived,indexing_status,completed_at,(coalesce(is_paused,false) OR indexing_status='paused')::boolean AS paused,
       data_source_type,coalesce(data_source_info,'')::text AS source,doc_form
FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
AND id=ANY(sqlc.arg(ids)::text[]::uuid[]) ORDER BY id FOR UPDATE;

-- name: SetDocumentAvailability :exec
UPDATE documents SET enabled=sqlc.arg(enabled),archived=sqlc.arg(archived),
    disabled_at=CASE WHEN sqlc.arg(enabled) THEN NULL ELSE coalesce(disabled_at,now()) END,
    disabled_by=CASE WHEN sqlc.arg(enabled) THEN NULL ELSE coalesce(disabled_by,sqlc.arg(actor)::text::uuid) END,
    archived_at=CASE WHEN NOT sqlc.arg(archived) THEN NULL ELSE coalesce(archived_at,now()) END,
    archived_by=CASE WHEN NOT sqlc.arg(archived) THEN NULL ELSE coalesce(archived_by,sqlc.arg(actor)::text::uuid) END,
    updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: SetDocumentPaused :exec
UPDATE documents d SET is_paused=sqlc.arg(paused)::boolean,
  indexing_status=CASE WHEN NOT sqlc.arg(paused)::boolean AND d.indexing_status='paused'
    THEN CASE WHEN EXISTS(SELECT FROM document_segments s WHERE s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id AND s.status IN ('waiting','indexing')) THEN 'indexing' ELSE 'waiting' END
    ELSE d.indexing_status END,
  paused_at=CASE WHEN sqlc.arg(paused)::boolean THEN now() END,
  paused_by=CASE WHEN sqlc.arg(paused)::boolean THEN sqlc.arg(actor)::text::uuid END,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: RetryDocument :exec
UPDATE documents SET indexing_status=CASE WHEN sqlc.arg(staged)::boolean THEN 'indexing' ELSE 'waiting' END,processing_started_at=now(),error=NULL,enabled=true,
  disabled_at=NULL,disabled_by=NULL,stopped_at=NULL,is_paused=false,paused_at=NULL,paused_by=NULL,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: SetTypedMetadata :execrows
UPDATE documents SET doc_type=sqlc.arg(doc_type)::text,doc_metadata=sqlc.arg(metadata)::jsonb,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: DropDocuments :execrows
WITH owned AS (
 SELECT id,tenant_id,dataset_id FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND id=ANY(sqlc.arg(ids)::text[]::uuid[])
), metadatas AS (
 DELETE FROM dataset_metadata_bindings b USING owned o WHERE b.tenant_id=o.tenant_id AND b.dataset_id=o.dataset_id AND b.document_id=o.id
), attachments AS (
 DELETE FROM segment_attachment_bindings b USING owned o WHERE b.tenant_id=o.tenant_id AND b.dataset_id=o.dataset_id AND b.document_id=o.id
), children AS (
 DELETE FROM child_chunks c USING owned o WHERE c.tenant_id=o.tenant_id AND c.dataset_id=o.dataset_id AND c.document_id=o.id
), summaries AS (
 DELETE FROM document_segment_summaries h USING owned o WHERE h.dataset_id=o.dataset_id AND h.document_id=o.id
), segments AS (
 DELETE FROM document_segments s USING owned o WHERE s.tenant_id=o.tenant_id AND s.dataset_id=o.dataset_id AND s.document_id=o.id
)
DELETE FROM documents d USING owned o WHERE d.id=o.id AND d.tenant_id=o.tenant_id AND d.dataset_id=o.dataset_id;
