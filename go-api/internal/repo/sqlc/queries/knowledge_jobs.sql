-- name: QueueKnowledgeWork :one
INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,document_id,kind,details)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(dataset)::text::uuid,nullif(sqlc.arg(document)::text,'')::uuid,sqlc.arg(kind),sqlc.arg(details)::jsonb)
RETURNING id;

-- name: DocumentCleanupScope :many
SELECT d.id::text AS document,coalesce(d.data_source_info,'')::text AS source,
 ARRAY(SELECT a.attachment_id::text FROM segment_attachment_bindings a WHERE a.tenant_id=d.tenant_id AND a.dataset_id=d.dataset_id AND a.document_id=d.id)::text[] AS files,
 ARRAY(SELECT s.index_node_id::text FROM document_segments s WHERE s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id AND s.index_node_id IS NOT NULL
       UNION SELECT c.index_node_id::text FROM child_chunks c WHERE c.tenant_id=d.tenant_id AND c.dataset_id=d.dataset_id AND c.document_id=d.id AND c.index_node_id IS NOT NULL
       UNION SELECT h.summary_index_node_id::text FROM document_segment_summaries h WHERE h.dataset_id=d.dataset_id AND h.document_id=d.id AND h.summary_index_node_id IS NOT NULL)::text[] AS nodes
FROM documents d JOIN datasets k ON k.tenant_id=d.tenant_id AND k.id=d.dataset_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
AND (cardinality(sqlc.arg(ids)::text[])=0 OR d.id=ANY(sqlc.arg(ids)::text[]::uuid[])) ORDER BY d.id;

-- name: ClaimKnowledgeJob :one
WITH ready AS (
 SELECT j.id FROM go_knowledge_jobs j
 WHERE j.completed_at IS NULL AND j.available_at<=now() AND j.kind=ANY(sqlc.arg(kinds)::text[])
 AND NOT EXISTS(SELECT 1 FROM go_knowledge_jobs older WHERE older.tenant_id=j.tenant_id AND older.dataset_id=j.dataset_id
     AND j.kind<>'vector_usage' AND older.kind<>'vector_usage'
     AND older.document_id IS NOT DISTINCT FROM j.document_id AND older.id<j.id AND older.completed_at IS NULL
     AND NOT (older.kind='files' AND coalesce(older.details->>'detached','')='true'))
 ORDER BY j.available_at,j.id FOR UPDATE OF j SKIP LOCKED LIMIT 1
)
UPDATE go_knowledge_jobs j SET lease=sqlc.arg(lease)::text::uuid,attempt=j.attempt+1,
 available_at=now()+sqlc.arg(ttl_ms)::bigint*interval '1 millisecond'
FROM ready WHERE j.id=ready.id RETURNING j.id,j.tenant_id::text AS tenant,j.dataset_id::text AS dataset,
 coalesce(j.document_id::text,'')::text AS document,j.kind,j.details,j.attempt;

-- name: ExtendKnowledgeLease :execrows
UPDATE go_knowledge_jobs SET available_at=clock_timestamp()+sqlc.arg(ttl_ms)::bigint*interval '1 millisecond'
WHERE id=sqlc.arg(job_id)::bigint AND tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND completed_at IS NULL AND available_at>clock_timestamp();

-- name: LockKnowledgeLease :one
SELECT id FROM go_knowledge_jobs WHERE id=sqlc.arg(job_id)::bigint
 AND tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND document_id IS NOT DISTINCT FROM nullif(sqlc.arg(document)::text,'')::uuid AND kind=sqlc.arg(kind)
 AND lease=sqlc.arg(lease)::text::uuid AND completed_at IS NULL AND available_at>clock_timestamp() FOR UPDATE;

-- name: RetryKnowledgeLease :execrows
UPDATE go_knowledge_jobs SET lease=NULL,available_at=now()+sqlc.arg(delay_ms)::bigint*interval '1 millisecond',last_error=sqlc.arg(reason)::text
WHERE id=sqlc.arg(job_id)::bigint AND tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND completed_at IS NULL AND available_at>clock_timestamp();

-- name: PromoteKnowledgeJob :execrows
UPDATE go_knowledge_jobs SET lease=NULL,attempt=0,available_at=now(),last_error=NULL,
 kind=sqlc.arg(next_kind),details=sqlc.arg(details)::jsonb
WHERE id=sqlc.arg(job_id)::bigint AND tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND completed_at IS NULL AND available_at>clock_timestamp();

-- name: AckKnowledgeJob :execrows
DELETE FROM go_knowledge_jobs WHERE id=sqlc.arg(job_id)::bigint AND tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND completed_at IS NULL AND available_at>clock_timestamp();

-- name: SaveImportReport :execrows
UPDATE go_knowledge_jobs SET lease=NULL,completed_at=now(),result=sqlc.arg(result)::jsonb
WHERE id=sqlc.arg(job_id)::bigint AND tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND completed_at IS NULL AND available_at>clock_timestamp();

-- name: SegmentImportReport :one
SELECT dataset_id::text AS dataset,result FROM go_knowledge_jobs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND details->>'job_id'=sqlc.arg(public_id)::text
 AND (completed_at>now()-interval '10 minutes' OR (completed_at IS NULL AND created_at>now()-interval '24 hours'));

-- name: ExpireImportReports :exec
DELETE FROM go_knowledge_jobs WHERE result IS NOT NULL AND completed_at IS NOT NULL AND completed_at<=now()-interval '10 minutes';

-- name: KnowledgeJobActor :one
SELECT j.role FROM tenant_account_joins j JOIN tenants t ON t.id=j.tenant_id AND t.status='normal'
 JOIN accounts a ON a.id=j.account_id AND a.status='active'
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.account_id=sqlc.arg(actor)::text::uuid FOR SHARE OF j;

-- name: ParkFailedIndex :execrows
UPDATE go_knowledge_jobs SET completed_at=clock_timestamp(),lease=NULL,last_error=sqlc.arg(reason)::text,details=sqlc.arg(details)::jsonb
WHERE id=sqlc.arg(job_id)::bigint AND tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND document_id=sqlc.arg(document)::text::uuid AND kind='refresh' AND lease=sqlc.arg(lease)::text::uuid
 AND completed_at IS NULL AND available_at>clock_timestamp();

-- name: TakeFailedIndex :one
DELETE FROM go_knowledge_jobs old WHERE old.id=(
 SELECT j.id FROM go_knowledge_jobs j JOIN documents d ON d.id=j.document_id AND d.dataset_id=j.dataset_id AND d.tenant_id=j.tenant_id
 WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.dataset_id=sqlc.arg(dataset)::text::uuid AND j.document_id=sqlc.arg(document)::text::uuid
  AND j.kind='refresh' AND j.completed_at IS NOT NULL AND j.result IS NULL AND j.details->>'batch'=d.batch
 ORDER BY j.id DESC LIMIT 1 FOR UPDATE OF j
) RETURNING old.details;

-- name: RetireFailedIndexes :exec
UPDATE go_knowledge_jobs SET kind='purge',completed_at=NULL,attempt=0,available_at=now(),last_error=NULL
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND (cardinality(sqlc.arg(ids)::text[])=0 OR document_id=ANY(sqlc.arg(ids)::text[]::uuid[]))
 AND kind='refresh' AND completed_at IS NOT NULL AND result IS NULL;

-- name: PendingDatasetJobs :one
SELECT count(*) FROM go_knowledge_jobs
WHERE completed_at IS NULL AND available_at<=now();

-- name: QueueVectorUsageRefresh :exec
INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,kind)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(dataset)::text::uuid,'vector_usage')
ON CONFLICT (tenant_id) WHERE kind='vector_usage' AND attempt=0 AND completed_at IS NULL DO NOTHING;
