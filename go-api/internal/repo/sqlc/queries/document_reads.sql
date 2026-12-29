-- name: DocumentPage :one
WITH choices AS (
    SELECT d.id,d.created_at,d.position,
        CASE WHEN sqlc.arg(by_hits)::boolean THEN coalesce((SELECT sum(s.hit_count)
            FROM document_segments s WHERE s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id),0) END AS hits
    FROM documents d WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
    AND d.name LIKE '%'||sqlc.arg(keyword)::text||'%'
    AND (sqlc.arg(status)::text='' OR sqlc.arg(status)::text=CASE
      WHEN d.is_paused AND d.indexing_status NOT IN ('completed','error') THEN 'paused'
      WHEN d.indexing_status='waiting' THEN 'queuing'
      WHEN d.indexing_status='error' THEN 'error'
      WHEN d.indexing_status<>'completed' THEN 'indexing'
      WHEN d.archived THEN 'archived' WHEN d.enabled THEN 'available' ELSE 'disabled' END)
)
SELECT (SELECT count(*) FROM choices)::bigint AS total,
       ARRAY(SELECT id::text FROM choices ORDER BY
          CASE WHEN sqlc.arg(ascending)::boolean THEN hits END ASC, hits DESC,
          CASE WHEN NOT sqlc.arg(by_hits)::boolean AND sqlc.arg(ascending)::boolean THEN created_at END ASC,
          CASE WHEN NOT sqlc.arg(by_hits)::boolean THEN created_at END DESC,
          CASE WHEN sqlc.arg(ascending)::boolean THEN position END ASC,position DESC,id
          LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint)::text[] AS results;

-- name: DocumentViews :many
SELECT d.id::text AS id,d.position,d.name,d.data_source_type,coalesce(d.data_source_info,'')::text AS source,
    coalesce(d.dataset_process_rule_id::text,'')::text AS rule_id,d.created_from,d.created_by::text AS actor,d.created_at,d.updated_at,
    d.tokens,d.word_count,d.indexing_status,d.is_paused,d.indexing_latency,d.completed_at,d.error,d.enabled,d.disabled_at,
    coalesce(d.disabled_by::text,'')::text AS disabled_by,d.archived,d.doc_form,d.doc_type,d.doc_language,d.need_summary,
    coalesce(r.mode,'')::text AS rule_mode,coalesce(r.rules,'')::text AS rule_data,coalesce(u.name,'')::text AS uploader,
    k.built_in_field_enabled,
    coalesce((SELECT jsonb_agg(jsonb_build_object('id',m.id,'type',m.type,'name',m.name,'value',d.doc_metadata->m.name) ORDER BY m.created_at,m.id)
         FROM dataset_metadatas m JOIN dataset_metadata_bindings b ON b.tenant_id=m.tenant_id AND b.dataset_id=m.dataset_id AND b.metadata_id=m.id
         WHERE m.tenant_id=d.tenant_id AND m.dataset_id=d.dataset_id AND b.document_id=d.id),'[]'::jsonb)::jsonb AS metadata,
    coalesce((SELECT sum(s.hit_count) FROM document_segments s WHERE s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id),0)::bigint AS hits,
    (SELECT count(*) FROM document_segments s WHERE s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id AND s.status<>'re_segment')::bigint AS segments,
    (SELECT count(*) FROM document_segments s WHERE s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id AND s.status<>'re_segment' AND s.completed_at IS NOT NULL)::bigint AS completed,
    (coalesce(d.need_summary,false) AND coalesce(k.summary_index_setting->>'enable','')='true' AND EXISTS(
        SELECT 1 FROM document_segment_summaries h JOIN document_segments s ON s.id=h.chunk_id AND s.dataset_id=h.dataset_id AND s.document_id=h.document_id
        WHERE s.tenant_id=d.tenant_id AND h.dataset_id=d.dataset_id AND h.document_id=d.id AND s.status<>'re_segment' AND h.enabled AND h.status IN ('not_started','generating')))::boolean AS summarizing
FROM documents d JOIN datasets k ON k.tenant_id=d.tenant_id AND k.id=d.dataset_id
LEFT JOIN dataset_process_rules r ON r.id=d.dataset_process_rule_id AND r.dataset_id=d.dataset_id
LEFT JOIN accounts u ON u.id=d.created_by
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid AND d.id=ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY array_position(sqlc.arg(ids)::text[],d.id::text);

-- name: DocumentFiles :many
SELECT f.id::text AS id,f.name,f.size,f.extension,f.mime_type,f.created_by::text AS actor,f.created_at
FROM upload_files f WHERE f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND f.created_by_role='account';

-- name: DocumentDataset :one
SELECT dataset_id::text FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: LatestProcessRule :one
SELECT r.mode,coalesce(r.rules,'')::text AS rules FROM dataset_process_rules r JOIN datasets k ON r.dataset_id=k.id
WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.id=sqlc.arg(dataset)::text::uuid ORDER BY r.created_at DESC,r.id DESC LIMIT 1;

-- name: DocumentProgress :many
SELECT d.id::text AS id,d.indexing_status,d.is_paused,d.enabled,d.archived,d.processing_started_at,d.parsing_completed_at,d.cleaning_completed_at,
       d.splitting_completed_at,d.completed_at,d.paused_at,d.error,d.stopped_at,
       count(s.id)::bigint AS total,count(s.completed_at)::bigint AS completed
FROM documents d LEFT JOIN document_segments s ON s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id AND s.status<>'re_segment'
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
AND (sqlc.arg(batch)::text='' OR d.batch=sqlc.arg(batch)::text)
AND (sqlc.arg(document)::text='' OR d.id=nullif(sqlc.arg(document)::text,'')::uuid)
GROUP BY d.id ORDER BY d.position,d.id;
