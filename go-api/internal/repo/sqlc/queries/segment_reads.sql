-- name: SegmentParent :one
SELECT d.doc_form,d.indexing_status,d.enabled,d.archived,coalesce(d.dataset_process_rule_id::text,'')::text AS rule_id,coalesce(k.indexing_technique,'')::text AS technique,
    coalesce(k.embedding_model,'')::text AS model,coalesce(k.embedding_model_provider,'')::text AS provider
FROM documents d JOIN datasets k ON k.id=d.dataset_id AND k.tenant_id=d.tenant_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid AND d.id=sqlc.arg(document)::text::uuid;

-- name: SegmentPage :one
WITH matches AS (
 SELECT s.id,s.position FROM document_segments s
 WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid AND s.document_id=sqlc.arg(document)::text::uuid
 AND (cardinality(sqlc.arg(statuses)::text[])=0 OR s.status=ANY(sqlc.arg(statuses)::text[]))
 AND (sqlc.arg(enabled)::text NOT IN ('true','false') OR s.enabled=(sqlc.arg(enabled)::text='true'))
 AND s.hit_count>=sqlc.arg(hits)::int
 AND (sqlc.arg(keyword)::text='' OR strpos(lower(s.content),lower(sqlc.arg(keyword)::text))>0
     OR strpos(lower(array_to_string(ARRAY(SELECT jsonb_array_elements_text(
          CASE WHEN jsonb_typeof(s.keywords::jsonb)='array' THEN s.keywords::jsonb ELSE '[]'::jsonb END)),',')),lower(sqlc.arg(keyword)::text))>0)
)
SELECT (SELECT count(*) FROM matches)::bigint AS total,ARRAY(SELECT id::text FROM matches ORDER BY position,id
 LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint)::text[] AS results;

-- name: SegmentViews :many
SELECT s.id::text AS id,s.position,s.document_id::text AS document,s.content,s.answer,s.word_count,s.tokens,s.keywords,
 s.index_node_id,s.index_node_hash,s.hit_count,s.enabled,s.disabled_at,coalesce(s.disabled_by::text,'')::text AS disabled_by,
 s.status,s.created_by::text AS actor,s.created_at,s.updated_at,coalesce(s.updated_by::text,'')::text AS updated_by,s.indexing_at,s.completed_at,s.error,s.stopped_at,
 (SELECT h.summary_content FROM document_segment_summaries h WHERE h.chunk_id=s.id AND h.dataset_id=s.dataset_id
  AND h.document_id=s.document_id ORDER BY h.updated_at DESC,h.id LIMIT 1) AS summary,
 coalesce((SELECT jsonb_agg(jsonb_build_object('id',c.id,'segment_id',c.segment_id,'content',c.content,'position',c.position,'type',c.type,
     'word_count',c.word_count,'created_at',floor(extract(epoch FROM c.created_at)),'updated_at',floor(extract(epoch FROM c.updated_at))) ORDER BY c.position,c.id)
    FROM child_chunks c WHERE c.segment_id=s.id AND c.tenant_id=s.tenant_id AND c.dataset_id=s.dataset_id AND c.document_id=s.document_id),'[]'::jsonb)::jsonb AS children,
 coalesce((SELECT jsonb_agg(jsonb_build_object('id',u.id,'name',u.name,'extension',u.extension,'size',u.size,
     'mime_type',coalesce(nullif(u.mime_type,''),'application/octet-stream')) ORDER BY b.created_at,b.id)
    FROM segment_attachment_bindings b JOIN upload_files u ON u.id=b.attachment_id AND u.tenant_id=b.tenant_id
    WHERE b.segment_id=s.id AND b.tenant_id=s.tenant_id AND b.dataset_id=s.dataset_id AND b.document_id=s.document_id),'[]'::jsonb)::jsonb AS attachments
FROM document_segments s JOIN documents d ON d.id=s.document_id AND d.tenant_id=s.tenant_id AND d.dataset_id=s.dataset_id
WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid AND (sqlc.arg(document)::text='' OR s.document_id=nullif(sqlc.arg(document)::text,'')::uuid)
 AND s.id=ANY(sqlc.arg(ids)::text[]::uuid[]) ORDER BY array_position(sqlc.arg(ids)::text[],s.id::text);

-- name: ChildChunkPage :one
WITH children AS (
 SELECT c.id,c.segment_id,c.content,c.word_count,c.position,c.type,
  floor(extract(epoch FROM c.created_at)) AS created_at,floor(extract(epoch FROM c.updated_at)) AS updated_at
 FROM child_chunks c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.dataset_id=sqlc.arg(dataset)::text::uuid
 AND c.document_id=sqlc.arg(document)::text::uuid AND c.segment_id=sqlc.arg(segment)::text::uuid
 AND strpos(lower(c.content),lower(sqlc.arg(keyword)::text))>0
), paged AS (SELECT * FROM children ORDER BY position,id LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint)
SELECT (SELECT count(*) FROM children)::bigint AS total,coalesce((SELECT jsonb_agg(to_jsonb(c) ORDER BY c.position,c.id) FROM paged c),'[]'::jsonb)::jsonb AS results;

-- name: SegmentOwner :one
SELECT s.id::text AS id FROM document_segments s JOIN documents d ON d.id=s.document_id AND d.dataset_id=s.dataset_id AND d.tenant_id=s.tenant_id
WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid
 AND s.document_id=sqlc.arg(document)::text::uuid AND s.id=sqlc.arg(segment)::text::uuid;
