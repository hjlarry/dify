-- name: QueueAgentInvestigation :execrows
INSERT INTO go_agent_investigations(tenant_id,app_id,report_id,digest,payload)
VALUES (sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(report)::text::uuid,sqlc.arg(digest),sqlc.arg(payload))
ON CONFLICT (tenant_id,app_id,report_id) DO UPDATE SET digest=excluded.digest
WHERE go_agent_investigations.digest=excluded.digest;

-- name: ClaimAgentInvestigation :one
WITH next_job AS (
    SELECT j.tenant_id,j.app_id,j.report_id FROM go_agent_investigations j
    WHERE j.state IN ('ready','running') AND j.available_at<=clock_timestamp()
    ORDER BY j.available_at,j.report_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE go_agent_investigations j SET state='running',lease=sqlc.arg(lease)::text::uuid,attempt=j.attempt+1,
    available_at=clock_timestamp()+interval '3 minutes'
FROM next_job n WHERE j.tenant_id=n.tenant_id AND j.app_id=n.app_id AND j.report_id=n.report_id
RETURNING j.tenant_id::text AS tenant,j.app_id::text AS app,j.report_id::text AS report,j.payload,j.digest,j.attempt;

-- name: SettleAgentInvestigation :execrows
UPDATE go_agent_investigations j SET state=sqlc.arg(outcome)::text,lease=NULL,
    payload=CASE WHEN sqlc.arg(outcome)::text='ready' THEN j.payload ELSE NULL END,
    available_at=clock_timestamp()+sqlc.arg(delay_seconds)::int*interval '1 second'
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid
 AND j.report_id=sqlc.arg(report)::text::uuid AND j.state='running'
 AND j.lease=sqlc.arg(lease)::text::uuid AND j.available_at>clock_timestamp();
