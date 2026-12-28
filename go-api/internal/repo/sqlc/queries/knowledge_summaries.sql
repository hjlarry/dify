-- name: EnableDocumentSummary :exec
UPDATE documents SET need_summary=true,updated_at=now() WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: DocumentSummaryStatus :many
SELECT coalesce(s.id::text,'')::text AS segment,coalesce(s.position,0)::int AS position,
 coalesce(m.status,'not_started')::text AS status,
 (m.summary_content IS NOT NULL)::boolean AS has_preview,
 coalesce(CASE WHEN length(m.summary_content)>100 THEN left(m.summary_content,100)||'...' ELSE m.summary_content END,'')::text AS preview,
 m.error,m.created_at,m.updated_at
FROM documents d
LEFT JOIN document_segments s ON s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id
 AND s.status='completed' AND s.enabled
LEFT JOIN LATERAL (
 SELECT x.status,x.summary_content,x.error,x.created_at,x.updated_at FROM document_segment_summaries x
 WHERE x.dataset_id=d.dataset_id AND x.document_id=d.id AND x.chunk_id=s.id AND x.enabled
 ORDER BY x.updated_at DESC,x.id DESC LIMIT 1
) m ON true
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid AND d.id=sqlc.arg(document)::text::uuid
ORDER BY s.position,s.id;

-- name: AutoDisabledDocuments :many
SELECT l.document_id::text AS id FROM dataset_auto_disable_logs l
JOIN datasets d ON d.tenant_id=l.tenant_id AND d.id=l.dataset_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid
 AND l.created_at>=now()-interval '30 days'
ORDER BY l.created_at DESC,l.id;

-- name: QueueSegmentSummaries :exec
INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,document_id,kind,details)
SELECT s.tenant_id,s.dataset_id,s.document_id,'summary',j.details || jsonb_build_object(
 'segments',jsonb_build_array(s.id),'hash',coalesce(s.index_node_hash,''),'parent_node',coalesce(s.index_node_id,''),
 'summary_id',coalesce(h.id,gen_random_uuid()),'previous',h.id IS NOT NULL)
FROM go_knowledge_jobs j
JOIN document_segments s ON s.document_id=j.document_id AND s.dataset_id=j.dataset_id AND s.tenant_id=j.tenant_id
LEFT JOIN LATERAL (
 SELECT x.id FROM document_segment_summaries x
 WHERE x.dataset_id=s.dataset_id AND x.document_id=s.document_id AND x.chunk_id=s.id
 ORDER BY x.updated_at DESC,x.id DESC LIMIT 1
) h ON true
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.dataset_id=sqlc.arg(dataset)::text::uuid AND j.document_id=sqlc.arg(document)::text::uuid
 AND j.id=sqlc.arg(job_id)::bigint AND j.kind='summary' AND j.lease=sqlc.arg(lease)::text::uuid
 AND s.enabled AND s.status='completed' AND (cardinality(sqlc.arg(ids)::text[])=0 OR s.id=ANY(sqlc.arg(ids)::text[]::uuid[]))
ORDER BY s.position,s.id;

-- name: BeginSegmentSummary :execrows
INSERT INTO document_segment_summaries AS h(id,dataset_id,document_id,chunk_id,status)
SELECT sqlc.arg(id)::text::uuid,s.dataset_id,s.document_id,s.id,'generating'
FROM document_segments s
WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid
 AND s.document_id=sqlc.arg(document)::text::uuid AND s.id=sqlc.arg(segment)::text::uuid AND s.enabled AND s.status='completed'
ON CONFLICT (id) DO UPDATE SET status='generating',enabled=true,disabled_at=NULL,disabled_by=NULL,error=NULL,updated_at=now()
WHERE h.dataset_id=excluded.dataset_id AND h.document_id=excluded.document_id AND h.chunk_id=excluded.chunk_id;

-- name: StageSegmentSummary :execrows
UPDATE document_segment_summaries h
SET summary_content=sqlc.arg(content)::text,summary_index_node_id=sqlc.arg(node)::text,summary_index_node_hash=sqlc.arg(hash)::text,tokens=sqlc.arg(tokens)::int,updated_at=now()
FROM document_segments s
WHERE h.id=sqlc.arg(id)::text::uuid AND h.dataset_id=s.dataset_id AND h.document_id=s.document_id AND h.chunk_id=s.id AND h.status='generating'
 AND s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid
 AND s.document_id=sqlc.arg(document)::text::uuid AND s.id=sqlc.arg(segment)::text::uuid AND s.enabled AND s.status='completed';

-- name: EndSegmentSummary :execrows
UPDATE document_segment_summaries h
SET status=sqlc.arg(status)::text,error=nullif(sqlc.arg(reason)::text,''),updated_at=now()
FROM document_segments s
WHERE h.id=sqlc.arg(id)::text::uuid AND h.dataset_id=s.dataset_id AND h.document_id=s.document_id AND h.chunk_id=s.id AND h.status='generating'
 AND (sqlc.arg(node)::text='' OR h.summary_index_node_id=sqlc.arg(node)::text)
 AND s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.dataset_id=sqlc.arg(dataset)::text::uuid
 AND s.document_id=sqlc.arg(document)::text::uuid AND s.id=sqlc.arg(segment)::text::uuid;
