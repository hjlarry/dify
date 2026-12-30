-- Use the same eligibility predicate for discovery and for the locked
-- recheck. Dataset queries take a shared lock on the parent when recorded.
-- name: InactiveDatasets :many
SELECT k.tenant_id::text AS tenant,k.id::text AS dataset
FROM datasets k
WHERE (sqlc.arg(after_id)::text='' OR k.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
 AND (sqlc.arg(target)::text='' OR k.id=nullif(sqlc.arg(target)::text,'')::uuid)
 AND k.created_at<sqlc.arg(cutoff)::timestamp
 AND EXISTS(SELECT 1 FROM documents d WHERE d.dataset_id=k.id AND d.tenant_id=k.tenant_id
   AND d.enabled AND NOT d.archived AND d.indexing_status='completed' AND d.updated_at<sqlc.arg(cutoff)::timestamp)
 AND NOT EXISTS(SELECT 1 FROM documents d WHERE d.dataset_id=k.id AND d.tenant_id=k.tenant_id
   AND d.enabled AND NOT d.archived AND d.indexing_status='completed' AND d.updated_at>sqlc.arg(cutoff)::timestamp)
 AND NOT EXISTS(SELECT 1 FROM dataset_queries q WHERE q.dataset_id=k.id AND q.created_at>sqlc.arg(cutoff)::timestamp)
 AND NOT EXISTS(SELECT 1 FROM go_knowledge_jobs j WHERE j.tenant_id=k.tenant_id AND j.dataset_id=k.id
    AND j.completed_at IS NULL AND j.kind IN ('ingest','refresh','summary','csv'))
ORDER BY k.id LIMIT 50;

-- name: DisableInactiveDocuments :execrows
WITH recorded AS (
 INSERT INTO dataset_auto_disable_logs(tenant_id,dataset_id,document_id,notified)
 SELECT d.tenant_id,d.dataset_id,d.id,false FROM documents d
 WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
 AND d.enabled AND NOT d.archived AND sqlc.arg(record)::boolean
)
UPDATE documents SET enabled=false,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid;
