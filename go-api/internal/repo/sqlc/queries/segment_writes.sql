-- name: NextSegmentPosition :one
SELECT (coalesce(max(position),0)+1)::int FROM document_segments
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid;

-- name: LockDocumentSegments :many
SELECT s.id::text AS id,s.content,coalesce(s.answer,'')::text AS answer,s.word_count,s.tokens,s.enabled,s.status,
 coalesce(s.index_node_id,'')::text AS node,s.keywords,
 ARRAY(SELECT c.index_node_id::text FROM child_chunks c WHERE c.tenant_id=s.tenant_id AND c.dataset_id=s.dataset_id AND c.document_id=s.document_id AND c.segment_id=s.id AND c.index_node_id IS NOT NULL
 UNION SELECT h.summary_index_node_id::text FROM document_segment_summaries h WHERE h.dataset_id=s.dataset_id AND h.document_id=s.document_id AND h.chunk_id=s.id AND h.summary_index_node_id IS NOT NULL)::text[] AS related,
 ARRAY(SELECT b.attachment_id::text FROM segment_attachment_bindings b WHERE b.tenant_id=s.tenant_id AND b.dataset_id=s.dataset_id AND b.document_id=s.document_id AND b.segment_id=s.id)::text[] AS attachments
FROM document_segments s WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid
 AND s.document_id=sqlc.arg(document)::text::uuid AND s.id=ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY s.id FOR UPDATE OF s;

-- name: InsertDocumentSegment :exec
INSERT INTO document_segments(id,tenant_id,dataset_id,document_id,position,content,answer,word_count,tokens,keywords,index_node_id,index_node_hash,
 hit_count,enabled,status,created_by,indexing_at,completed_at)
VALUES(sqlc.arg(segment)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(dataset)::text::uuid,sqlc.arg(document)::text::uuid,sqlc.arg(position),
 sqlc.arg(content),nullif(sqlc.arg(answer)::text,''),sqlc.arg(words)::int,sqlc.arg(tokens)::int,sqlc.arg(keywords)::json,
 sqlc.arg(node)::text,sqlc.arg(hash)::text,0,true,'completed',sqlc.arg(actor)::text::uuid,now(),now());

-- name: EditDocumentSegment :exec
UPDATE document_segments SET content=sqlc.arg(content),answer=nullif(sqlc.arg(answer)::text,''),word_count=sqlc.arg(words)::int,
 tokens=sqlc.arg(tokens)::int,keywords=sqlc.arg(keywords)::json,index_node_hash=sqlc.arg(hash)::text,
 status=CASE WHEN sqlc.arg(text_changed)::boolean THEN 'completed' ELSE status END,
 indexing_at=CASE WHEN sqlc.arg(text_changed)::boolean THEN now() ELSE indexing_at END,
 completed_at=CASE WHEN sqlc.arg(text_changed)::boolean THEN now() ELSE completed_at END,
 updated_by=sqlc.arg(actor)::text::uuid,updated_at=clock_timestamp(),enabled=true,disabled_at=NULL,disabled_by=NULL
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid
 AND id=sqlc.arg(segment)::text::uuid;

-- name: SetSegmentEnabled :exec
UPDATE document_segments SET enabled=sqlc.arg(enabled)::boolean,disabled_at=CASE WHEN NOT sqlc.arg(enabled)::boolean THEN now() END,
 disabled_by=CASE WHEN NOT sqlc.arg(enabled)::boolean THEN sqlc.arg(actor)::text::uuid END,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid
 AND id=sqlc.arg(segment)::text::uuid;

-- name: AdjustDocumentWords :exec
UPDATE documents SET word_count=greatest(0,coalesce(word_count,0)+sqlc.arg(delta)::int),updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: ClearSegmentAttachments :exec
DELETE FROM segment_attachment_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND document_id=sqlc.arg(document)::text::uuid AND segment_id=sqlc.arg(segment)::text::uuid;

-- name: AddSegmentAttachment :execrows
INSERT INTO segment_attachment_bindings(id,tenant_id,dataset_id,document_id,segment_id,attachment_id)
SELECT sqlc.arg(binding)::text::uuid,s.tenant_id,s.dataset_id,s.document_id,s.id,f.id
FROM document_segments s JOIN upload_files f ON f.tenant_id=s.tenant_id AND f.id=sqlc.arg(file_id)::text::uuid
WHERE s.id=sqlc.arg(segment)::text::uuid AND s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid AND s.document_id=sqlc.arg(document)::text::uuid
FOR KEY SHARE OF f;

-- name: RemoveSegments :execrows
WITH owned AS (
 SELECT id,tenant_id,dataset_id,document_id FROM document_segments WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND document_id=sqlc.arg(document)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[])
), attachments AS (
 DELETE FROM segment_attachment_bindings b USING owned o WHERE b.tenant_id=o.tenant_id AND b.dataset_id=o.dataset_id AND b.document_id=o.document_id AND b.segment_id=o.id
), children AS (
 DELETE FROM child_chunks c USING owned o WHERE c.tenant_id=o.tenant_id AND c.dataset_id=o.dataset_id AND c.document_id=o.document_id AND c.segment_id=o.id
), summaries AS (
 DELETE FROM document_segment_summaries h USING owned o WHERE h.dataset_id=o.dataset_id AND h.document_id=o.document_id AND h.chunk_id=o.id
)
DELETE FROM document_segments s USING owned o WHERE s.id=o.id AND s.tenant_id=o.tenant_id AND s.dataset_id=o.dataset_id AND s.document_id=o.document_id;

-- name: ReplaceSegmentSummary :exec
WITH gone AS (
 DELETE FROM document_segment_summaries h USING document_segments s WHERE h.chunk_id=s.id AND h.dataset_id=s.dataset_id AND h.document_id=s.document_id
 AND s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid AND s.document_id=sqlc.arg(document)::text::uuid AND s.id=sqlc.arg(segment)::text::uuid
)
INSERT INTO document_segment_summaries(id,dataset_id,document_id,chunk_id,summary_content,summary_index_node_id,summary_index_node_hash,status)
SELECT sqlc.arg(id)::text::uuid,s.dataset_id,s.document_id,s.id,sqlc.arg(summary)::text,sqlc.arg(node)::text,sqlc.arg(hash)::text,'completed'
FROM document_segments s WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid AND s.document_id=sqlc.arg(document)::text::uuid
AND s.id=sqlc.arg(segment)::text::uuid AND sqlc.arg(summary)::text<>'';

-- name: LockSegmentChildren :many
SELECT id::text AS id,position,content,word_count,type,created_at,updated_at,coalesce(index_node_id,'')::text AS node
FROM child_chunks WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid
 AND segment_id=sqlc.arg(segment)::text::uuid ORDER BY position,id FOR UPDATE;

-- name: AddSegmentChild :exec
INSERT INTO child_chunks(id,tenant_id,dataset_id,document_id,segment_id,position,content,word_count,index_node_id,index_node_hash,type,created_by)
VALUES(sqlc.arg(child)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(dataset)::text::uuid,sqlc.arg(document)::text::uuid,
 sqlc.arg(segment)::text::uuid,sqlc.arg(position),sqlc.arg(content),sqlc.arg(words)::int,sqlc.arg(node)::text,sqlc.arg(hash)::text,sqlc.arg(kind),sqlc.arg(actor)::text::uuid);

-- name: EditSegmentChild :exec
UPDATE child_chunks SET content=sqlc.arg(content),word_count=sqlc.arg(words)::int,index_node_hash=sqlc.arg(hash)::text,
 type='customized',updated_by=sqlc.arg(actor)::text::uuid,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid
 AND segment_id=sqlc.arg(segment)::text::uuid AND id=sqlc.arg(child)::text::uuid;

-- name: RemoveSegmentChildren :exec
DELETE FROM child_chunks WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid
 AND segment_id=sqlc.arg(segment)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[]);
