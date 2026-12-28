-- name: SupersededIngest :one
SELECT EXISTS (SELECT 1 FROM go_knowledge_jobs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid
 AND kind='ingest' AND completed_at IS NULL AND id>sqlc.arg(job_id)::bigint);

-- name: ParsingDocument :exec
UPDATE documents SET indexing_status='parsing',processing_started_at=clock_timestamp(),error=NULL,
 parsing_completed_at=NULL,cleaning_completed_at=NULL,splitting_completed_at=NULL,completed_at=NULL,
 data_source_info=sqlc.arg(info)::text,stopped_at=NULL,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: SplittingDocument :exec
UPDATE documents SET indexing_status='splitting',parsing_completed_at=clock_timestamp(),data_source_info=sqlc.arg(info)::text,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: RestoreNotionIndex :exec
UPDATE documents SET indexing_status='completed',completed_at=CASE WHEN sqlc.arg(unchanged)::boolean THEN clock_timestamp() ELSE completed_at END,
 data_source_info=sqlc.arg(info)::text,error=NULL,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: FailIngestion :exec
UPDATE documents SET indexing_status='error',stopped_at=clock_timestamp(),error=sqlc.arg(reason)::text,data_source_info=sqlc.arg(info)::text,
 updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: RemoveIndexSegments :exec
WITH attachments AS (
 DELETE FROM segment_attachment_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid
), children AS (
 DELETE FROM child_chunks WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid
), summaries AS (
 DELETE FROM document_segment_summaries h USING documents d WHERE d.id=h.document_id AND d.dataset_id=h.dataset_id
 AND d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid AND d.id=sqlc.arg(document)::text::uuid
)
DELETE FROM document_segments WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid;

-- name: StageIndexSegments :exec
WITH pending AS (
 UPDATE document_segments SET status='indexing',indexing_at=clock_timestamp(),completed_at=NULL WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid
)
UPDATE documents SET indexing_status='indexing',cleaning_completed_at=clock_timestamp(),splitting_completed_at=clock_timestamp(),
 word_count=sqlc.arg(words)::int,data_source_info=sqlc.arg(info)::text,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: CompleteIndexSegments :one
WITH indexed AS (
 UPDATE document_segments SET status='completed',completed_at=clock_timestamp(),error=NULL,updated_at=clock_timestamp()
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid AND status IN ('indexing','waiting')
)
UPDATE documents d SET indexing_status='completed',error=NULL,completed_at=clock_timestamp(),updated_at=clock_timestamp(),
 data_source_info=sqlc.arg(info)::text,indexing_latency=sqlc.arg(elapsed)::float8,
 tokens=coalesce((SELECT sum(s.tokens) FROM document_segments s
 WHERE s.tenant_id=d.tenant_id AND s.dataset_id=d.dataset_id AND s.document_id=d.id),0)
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid RETURNING coalesce(d.need_summary,false)::boolean AS need_summary;
