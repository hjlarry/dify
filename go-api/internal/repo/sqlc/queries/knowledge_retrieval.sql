-- name: LegacySearchSettings :one
SELECT d.id::text AS id,d.name,d.description,d.provider,coalesce(d.indexing_technique,'')::text AS technique,
 d.retrieval_model,d.keyword_number,coalesce(d.embedding_model_provider,'')::text AS embedding_provider,
 coalesce(d.embedding_model,'')::text AS embedding_model,coalesce(b.collection_name,'')::text AS collection,d.is_multimodal,
 (d.collection_binding_id IS NOT NULL)::boolean AS has_binding,coalesce(d.index_struct,'')::text AS index_struct,
 (sqlc.arg(whitelist)::boolean AND EXISTS (SELECT 1 FROM whitelists w WHERE w.tenant_id=d.tenant_id AND w.category='vector_db'))::boolean AS use_tidb
FROM datasets d LEFT JOIN dataset_collection_bindings b ON b.id=d.collection_binding_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid;

-- name: LegacyKeywordIndex :one
SELECT k.data_source_type,k.keyword_table FROM dataset_keyword_tables k JOIN datasets d ON d.id=k.dataset_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid;

-- name: MatchMetadata :many
WITH predicates AS (
 SELECT p->>'name' AS field,p->>'comparison_operator' AS op,p->'value' AS expected,p->>'value' AS target
 FROM jsonb_array_elements(sqlc.arg(predicates)::jsonb) AS entries(p)
)
SELECT d.id::text AS id FROM documents d
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
 AND d.enabled AND NOT d.archived AND d.indexing_status='completed'
 AND coalesce((SELECT CASE WHEN sqlc.arg(any_of)::boolean THEN bool_or(matched) ELSE bool_and(matched) END
    FROM (SELECT coalesce(CASE
       WHEN p.op='empty' THEN d.doc_metadata->>p.field IS NULL
       WHEN p.op='not empty' THEN d.doc_metadata->>p.field IS NOT NULL
       WHEN p.op='not in' AND p.expected='[]'::jsonb THEN true
       WHEN d.doc_metadata->>p.field IS NULL THEN p.op IN ('is not','not contains','not in')
       WHEN p.op='is' THEN d.doc_metadata->p.field=p.expected
       WHEN p.op='is not' THEN jsonb_typeof(d.doc_metadata->p.field)=jsonb_typeof(p.expected) AND d.doc_metadata->p.field<>p.expected
       WHEN jsonb_typeof(d.doc_metadata->p.field)='string' THEN CASE p.op
         WHEN 'contains' THEN strpos(d.doc_metadata->>p.field,p.target)>0
         WHEN 'not contains' THEN strpos(d.doc_metadata->>p.field,p.target)=0
         WHEN 'start with' THEN starts_with(d.doc_metadata->>p.field,p.target)
         WHEN 'end with' THEN right(d.doc_metadata->>p.field,length(p.target))=p.target
         WHEN 'in' THEN jsonb_exists(p.expected,d.doc_metadata->>p.field)
         WHEN 'not in' THEN NOT jsonb_exists(p.expected,d.doc_metadata->>p.field) ELSE false END
       WHEN jsonb_typeof(d.doc_metadata->p.field)='number' AND jsonb_typeof(p.expected)='number' THEN CASE p.op
         WHEN '<' THEN d.doc_metadata->p.field<p.expected
         WHEN '>' THEN d.doc_metadata->p.field>p.expected
         WHEN '<=' THEN d.doc_metadata->p.field<=p.expected
         WHEN '>=' THEN d.doc_metadata->p.field>=p.expected ELSE false END
       ELSE false END,false) AS matched FROM predicates p) checked),true)
ORDER BY d.id;

-- name: KeywordSegments :many
SELECT s.id::text AS id,s.document_id::text AS document,s.index_node_id
FROM unnest(sqlc.arg(nodes)::text[]) WITH ORDINALITY AS terms(node,rank)
JOIN document_segments s ON s.index_node_id=terms.node
JOIN documents d ON d.id=s.document_id AND d.dataset_id=s.dataset_id AND d.tenant_id=s.tenant_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
 AND d.enabled AND NOT d.archived AND d.indexing_status='completed' AND s.enabled AND s.status='completed'
 AND (NOT sqlc.arg(filtered)::boolean OR d.id=ANY(sqlc.arg(documents)::text[]::uuid[]))
ORDER BY terms.rank,s.id LIMIT sqlc.arg(top_k)::int;

-- name: HitDocuments :many
SELECT d.id::text AS id,d.doc_form,d.data_source_type,d.name,d.doc_type,d.doc_metadata
FROM documents d JOIN datasets k ON k.id=d.dataset_id AND k.tenant_id=d.tenant_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid AND d.id=ANY(sqlc.arg(ids)::text[]::uuid[])
AND d.enabled AND NOT d.archived AND d.indexing_status='completed';

-- name: SetVectorRoute :execrows
UPDATE datasets SET index_struct=sqlc.arg(route)::text
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(dataset)::text::uuid AND indexing_technique='high_quality'
 AND (index_struct IS NULL OR index_struct IN ('','{}','null'));
