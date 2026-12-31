-- name: QdrantIndexCollections :many
SELECT collection_name FROM dataset_collection_bindings ORDER BY id;

-- name: VectorMigrationPage :many
SELECT d.id::text AS dataset,d.tenant_id::text AS tenant
FROM datasets d
WHERE d.indexing_technique='high_quality'
 AND (sqlc.arg(after_id)::text='' OR d.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY d.id LIMIT 50;

-- name: VectorMigrationSettings :one
SELECT d.created_by::text AS creator,d.xmin::text AS revision,d.keyword_number,d.is_multimodal,coalesce(d.index_struct,'')::text AS route,
 coalesce(d.embedding_model_provider,'')::text AS embedding_provider,
 coalesce(d.embedding_model,'')::text AS embedding_model,
 coalesce(b.collection_name,'')::text AS collection,(d.collection_binding_id IS NOT NULL)::boolean AS has_binding,
 (EXISTS(SELECT 1 FROM go_knowledge_jobs j WHERE j.tenant_id=d.tenant_id AND j.dataset_id=d.id AND j.completed_at IS NULL))::boolean AS busy
FROM datasets d LEFT JOIN dataset_collection_bindings b ON b.id=d.collection_binding_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid
 AND d.indexing_technique='high_quality';

-- name: VectorMigrationPoints :many
SELECT p.id::text AS row_id,p.document_id::text AS document,p.content,
 coalesce(p.index_node_id,'')::text AS node,coalesce(p.index_node_hash,'')::text AS hash
FROM (
 SELECT s.id,s.document_id,s.content,s.index_node_id,s.index_node_hash
 FROM document_segments s JOIN documents d ON d.id=s.document_id AND d.dataset_id=s.dataset_id AND d.tenant_id=s.tenant_id
 WHERE NOT sqlc.arg(children)::boolean
 AND s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid
 AND d.indexing_status='completed' AND d.enabled AND NOT d.archived AND s.status='completed' AND s.enabled
 UNION ALL
 SELECT c.id,c.document_id,c.content,c.index_node_id,c.index_node_hash
 FROM child_chunks c JOIN document_segments s ON s.id=c.segment_id AND s.document_id=c.document_id
  AND s.dataset_id=c.dataset_id AND s.tenant_id=c.tenant_id
 JOIN documents d ON d.id=s.document_id AND d.dataset_id=s.dataset_id AND d.tenant_id=s.tenant_id
 JOIN dataset_process_rules r ON r.id=d.dataset_process_rule_id AND r.dataset_id=d.dataset_id
 WHERE sqlc.arg(children)::boolean
 AND c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.dataset_id=sqlc.arg(dataset)::text::uuid
 AND d.indexing_status='completed' AND d.enabled AND NOT d.archived AND s.status='completed' AND s.enabled
 AND d.doc_form='hierarchical_model' AND r.mode='hierarchical'
 AND nullif(r.rules,'')::jsonb->>'parent_mode' IN ('paragraph','full-doc')
) p WHERE (sqlc.arg(after_id)::text='' OR p.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY p.id LIMIT 256;

-- name: PublishMigratedVectorRoute :execrows
UPDATE datasets d SET index_struct=sqlc.arg(route)::text
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid
 AND d.indexing_technique='high_quality' AND d.xmin::text=sqlc.arg(revision)::text
 AND NOT EXISTS(SELECT 1 FROM go_knowledge_jobs j WHERE j.tenant_id=d.tenant_id AND j.dataset_id=d.id AND j.completed_at IS NULL);
