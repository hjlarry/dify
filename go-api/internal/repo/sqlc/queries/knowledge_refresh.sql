-- name: ReadIndexSegments :many
SELECT s.id::text AS id, s.content, coalesce(s.index_node_id,'')::text AS node,
 coalesce(s.index_node_hash,'')::text AS hash, s.enabled,s.status,s.keywords,
 ARRAY(SELECT a.attachment_id::text FROM segment_attachment_bindings a
       WHERE a.tenant_id=s.tenant_id AND a.dataset_id=s.dataset_id AND a.document_id=s.document_id AND a.segment_id=s.id
       ORDER BY a.attachment_id)::text[] AS files
FROM document_segments s
WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid AND s.document_id=sqlc.arg(document)::text::uuid
 AND (cardinality(sqlc.arg(ids)::text[])=0 OR s.id=ANY(sqlc.arg(ids)::text[]::uuid[]))
ORDER BY s.position,s.id;

-- name: ReadRelatedIndexNodes :many
SELECT c.segment_id::text AS segment,c.id::text AS id, c.content,coalesce(c.index_node_id,'')::text AS node,coalesce(c.index_node_hash,'')::text AS hash,
 c.type::text AS kind,true AS enabled,''::text AS status,c.position AS position
FROM child_chunks c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.dataset_id=sqlc.arg(dataset)::text::uuid AND c.document_id=sqlc.arg(document)::text::uuid
 AND (cardinality(sqlc.arg(ids)::text[])=0 OR c.segment_id=ANY(sqlc.arg(ids)::text[]::uuid[]))
UNION ALL
SELECT h.chunk_id::text AS segment,h.id::text AS id,coalesce(h.summary_content,''),coalesce(h.summary_index_node_id,'')::text,coalesce(h.summary_index_node_hash,'')::text,
 'summary'::text,h.enabled,h.status::text,0::integer
FROM document_segment_summaries h JOIN documents d ON h.document_id=d.id AND h.dataset_id=d.dataset_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid AND d.id=sqlc.arg(document)::text::uuid
 AND (cardinality(sqlc.arg(ids)::text[])=0 OR h.chunk_id=ANY(sqlc.arg(ids)::text[]::uuid[]))
ORDER BY segment,position,id;

-- name: StoreKeywordTable :exec
INSERT INTO dataset_keyword_tables(dataset_id,keyword_table,data_source_type)
SELECT d.id,sqlc.arg(data)::text,sqlc.arg(storage)::text FROM datasets d
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid
ON CONFLICT (dataset_id) DO UPDATE SET keyword_table=excluded.keyword_table;

-- name: StoreSegmentKeywords :exec
UPDATE document_segments s SET keywords=(sqlc.arg(entries)::jsonb -> s.index_node_id)::json
WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid AND s.document_id=sqlc.arg(document)::text::uuid
 AND s.index_node_id=ANY(sqlc.arg(nodes)::text[]);

-- name: ActiveAttachmentNodes :many
SELECT DISTINCT b.attachment_id::text AS id FROM segment_attachment_bindings b
JOIN document_segments s ON s.tenant_id=b.tenant_id AND s.dataset_id=b.dataset_id AND s.document_id=b.document_id AND s.id=b.segment_id
JOIN documents d ON d.tenant_id=b.tenant_id AND d.dataset_id=b.dataset_id AND d.id=b.document_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.dataset_id=sqlc.arg(dataset)::text::uuid
 AND b.attachment_id=ANY(sqlc.arg(files)::text[]::uuid[]) AND s.enabled AND d.enabled AND NOT d.archived
 AND s.status IN ('completed','indexing','waiting') AND d.indexing_status IN ('completed','indexing');
