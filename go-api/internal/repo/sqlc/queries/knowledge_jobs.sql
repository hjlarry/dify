-- name: QueueKnowledgeWork :one
INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,document_id,kind,details)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(dataset)::text::uuid,nullif(sqlc.arg(document)::text,'')::uuid,sqlc.arg(kind),sqlc.arg(details)::jsonb)
RETURNING id;

-- name: DocumentCleanupScope :many
SELECT d.id::text AS document,coalesce(d.data_source_info,'')::text AS source,
 coalesce(b.collection_name,'')::text AS collection,
 ARRAY(SELECT a.attachment_id::text FROM segment_attachment_bindings a WHERE a.tenant_id=d.tenant_id AND a.dataset_id=d.dataset_id AND a.document_id=d.id)::text[] AS files,
 ARRAY(SELECT s.index_node_id::text FROM document_segments s WHERE s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id AND s.index_node_id IS NOT NULL
       UNION SELECT c.index_node_id::text FROM child_chunks c WHERE c.tenant_id=d.tenant_id AND c.dataset_id=d.dataset_id AND c.document_id=d.id AND c.index_node_id IS NOT NULL
       UNION SELECT h.summary_index_node_id::text FROM document_segment_summaries h WHERE h.dataset_id=d.dataset_id AND h.document_id=d.id AND h.summary_index_node_id IS NOT NULL)::text[] AS nodes
FROM documents d JOIN datasets k ON k.tenant_id=d.tenant_id AND k.id=d.dataset_id
LEFT JOIN dataset_collection_bindings b ON b.id=k.collection_binding_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
AND (cardinality(sqlc.arg(ids)::text[])=0 OR d.id=ANY(sqlc.arg(ids)::text[]::uuid[])) ORDER BY d.id;
