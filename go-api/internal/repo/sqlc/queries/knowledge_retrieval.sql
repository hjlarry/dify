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

-- name: VectorDocumentAttachments :many
SELECT DISTINCT b.attachment_id::text AS attachment
FROM segment_attachment_bindings b
JOIN document_segments s ON s.id=b.segment_id AND s.tenant_id=b.tenant_id AND s.dataset_id=b.dataset_id AND s.document_id=b.document_id
JOIN documents d ON d.id=b.document_id AND d.tenant_id=b.tenant_id AND d.dataset_id=b.dataset_id
JOIN datasets k ON k.id=b.dataset_id AND k.tenant_id=b.tenant_id
JOIN upload_files u ON u.id=b.attachment_id AND u.tenant_id=b.tenant_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.dataset_id=sqlc.arg(dataset)::text::uuid
 AND b.document_id=ANY(sqlc.arg(documents)::text[]::uuid[])
 AND d.enabled AND NOT d.archived AND d.indexing_status='completed' AND s.enabled AND s.status='completed'
ORDER BY attachment;

-- name: VectorOwners :many
WITH candidates AS (
 SELECT s.id AS segment_id,s.document_id,s.tenant_id,s.dataset_id,s.id AS row_id,
  'segment'::text AS kind,coalesce(s.index_node_id,'')::text AS node,coalesce(s.index_node_hash,'')::text AS hash,s.content,s.position
 FROM document_segments s
 WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid AND s.index_node_id=ANY(sqlc.arg(nodes)::text[])
 UNION ALL
 SELECT c.segment_id,c.document_id,c.tenant_id,c.dataset_id,c.id,
  'child'::text,c.index_node_id,c.index_node_hash,c.content,c.position
 FROM child_chunks c
 WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.dataset_id=sqlc.arg(dataset)::text::uuid AND c.index_node_id=ANY(sqlc.arg(nodes)::text[])
 UNION ALL
 SELECT h.chunk_id,h.document_id,sqlc.arg(tenant)::text::uuid,h.dataset_id,h.id,
  'summary'::text,h.summary_index_node_id,h.summary_index_node_hash,h.summary_content,0::int
 FROM document_segment_summaries h
 WHERE h.dataset_id=sqlc.arg(dataset)::text::uuid AND h.enabled AND h.status='completed' AND h.summary_index_node_id=ANY(sqlc.arg(nodes)::text[])
 UNION ALL
 SELECT b.segment_id,b.document_id,b.tenant_id,b.dataset_id,b.attachment_id,
  'image'::text,b.attachment_id::text,''::text,u.name,0::int
 FROM segment_attachment_bindings b JOIN upload_files u ON u.tenant_id=b.tenant_id AND u.id=b.attachment_id
 WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.dataset_id=sqlc.arg(dataset)::text::uuid AND b.attachment_id=ANY(sqlc.arg(images)::text[]::uuid[])
)
SELECT r.segment_id::text AS segment,r.document_id::text AS document,r.row_id::text AS id,r.kind,r.node,coalesce(r.hash,'')::text AS hash,coalesce(r.content,'')::text AS content,r.position
FROM candidates r
JOIN document_segments s ON s.id=r.segment_id AND s.document_id=r.document_id AND s.dataset_id=r.dataset_id AND s.tenant_id=r.tenant_id
JOIN documents d ON d.id=r.document_id AND d.dataset_id=r.dataset_id AND d.tenant_id=r.tenant_id
JOIN datasets k ON k.id=d.dataset_id AND k.tenant_id=d.tenant_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
 AND d.enabled AND NOT d.archived AND d.indexing_status='completed' AND s.enabled AND s.status='completed'
 AND (r.kind!='child' OR d.doc_form='hierarchical_model') AND (r.kind!='segment' OR d.doc_form!='hierarchical_model')
 AND (NOT sqlc.arg(filtered)::boolean OR d.id=ANY(sqlc.arg(documents)::text[]::uuid[]))
ORDER BY d.id,s.position,s.id,r.position,r.row_id;

-- name: RetrievalPrincipal :one
SELECT coalesce(CASE WHEN sqlc.arg(actor_role)::text='account'
       THEN (SELECT j.role FROM tenant_account_joins j JOIN accounts u ON u.id=j.account_id AND u.status='active'
             WHERE j.tenant_id=a.tenant_id AND j.account_id=sqlc.arg(actor)::text::uuid)
       WHEN sqlc.arg(actor_role)::text='end-user' AND EXISTS (
             SELECT 1 FROM end_users e WHERE e.tenant_id=a.tenant_id AND e.app_id=a.id AND e.id=sqlc.arg(actor)::text::uuid)
       THEN 'end-user' ELSE NULL END,'')::text AS member_role
FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal';

-- name: AvailableKnowledge :many
SELECT d.id::text AS id FROM datasets d
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=ANY(sqlc.arg(datasets)::text[]::uuid[])
AND (d.provider='external' OR EXISTS (SELECT 1 FROM documents doc WHERE doc.tenant_id=d.tenant_id
     AND doc.dataset_id=d.id AND doc.enabled AND NOT doc.archived AND doc.indexing_status='completed'));

-- name: RecordKnowledgeHits :exec
UPDATE document_segments s SET hit_count=s.hit_count+1
WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=ANY(sqlc.arg(datasets)::text[]::uuid[])
AND s.id=ANY(sqlc.arg(segments)::text[]::uuid[]) AND s.enabled AND s.status='completed'
AND EXISTS (SELECT 1 FROM documents doc WHERE doc.tenant_id=s.tenant_id AND doc.dataset_id=s.dataset_id
            AND doc.id=s.document_id AND doc.enabled AND NOT doc.archived AND doc.indexing_status='completed');
