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
