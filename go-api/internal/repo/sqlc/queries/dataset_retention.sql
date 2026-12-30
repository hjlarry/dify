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

-- name: PendingInactivityNotices :many
SELECT tenant_id::text AS tenant FROM dataset_auto_disable_logs
WHERE NOT notified AND (sqlc.arg(after_id)::text='' OR tenant_id>nullif(sqlc.arg(after_id)::text,'')::uuid)
GROUP BY tenant_id ORDER BY tenant_id LIMIT 50;

-- name: InactiveDocumentGroups :many
SELECT l.dataset_id::text AS dataset,coalesce(d.name,'')::text AS name,
 array_agg(l.id::text ORDER BY l.id)::text[] AS logs
FROM dataset_auto_disable_logs l LEFT JOIN datasets d ON d.id=l.dataset_id AND d.tenant_id=l.tenant_id
WHERE l.tenant_id=sqlc.arg(tenant)::text::uuid AND NOT l.notified
GROUP BY l.dataset_id,d.name ORDER BY min(l.created_at),l.dataset_id;

-- name: InactivityNoticeOwner :one
SELECT a.email,coalesce(a.interface_language,'en-US')::text AS language
FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id JOIN tenants t ON t.id=j.tenant_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.role='owner' AND a.status='active'
ORDER BY j.created_at,j.id LIMIT 1;

-- name: MarkInactiveNotices :exec
UPDATE dataset_auto_disable_logs SET notified=true
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND NOT notified AND id=ANY(sqlc.arg(logs)::text[]::uuid[]);
