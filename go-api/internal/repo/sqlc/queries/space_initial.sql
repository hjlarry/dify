-- name: StageInitialSource :execrows
INSERT INTO go_knowledge_fs_initial_sources(tenant_id,operation_id,control_space_id,account_id,selection_hash,payload)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(command)::text::uuid,sqlc.arg(control)::text::uuid,
 sqlc.arg(actor)::text::uuid,sqlc.arg(digest)::text,sqlc.arg(payload)::jsonb)
ON CONFLICT(tenant_id,operation_id) DO UPDATE
SET selection_hash=excluded.selection_hash
WHERE go_knowledge_fs_initial_sources.control_space_id=excluded.control_space_id
 AND go_knowledge_fs_initial_sources.account_id=excluded.account_id
 AND go_knowledge_fs_initial_sources.selection_hash=excluded.selection_hash;

-- name: ClaimInitialSource :one
WITH due AS (
 SELECT j.tenant_id,j.operation_id,coalesce(c.state,'deleted')::text AS space_state
 FROM go_knowledge_fs_initial_sources j
 LEFT JOIN knowledge_fs_control_spaces c ON c.id=j.control_space_id AND c.tenant_id=j.tenant_id
 WHERE j.state='queued' AND j.available_at<=clock_timestamp()
 ORDER BY j.available_at,j.operation_id LIMIT 1 FOR UPDATE OF j SKIP LOCKED
)
UPDATE go_knowledge_fs_initial_sources j
SET lease=sqlc.arg(receipt)::text::uuid,attempts=attempts+1,
 available_at=clock_timestamp()+sqlc.arg(lease_seconds)::int*interval '1 second'
FROM due WHERE due.tenant_id=j.tenant_id AND due.operation_id=j.operation_id
RETURNING j.tenant_id::text AS tenant,j.operation_id::text AS command,j.control_space_id::text AS control,
 j.account_id::text AS actor,j.workflow_id,j.payload,j.attempts,due.space_state;

-- name: SettleInitialSource :execrows
UPDATE go_knowledge_fs_initial_sources SET lease=NULL,
 state=sqlc.arg(outcome)::text,workflow_id=sqlc.arg(workflow)::text,
 payload=CASE WHEN sqlc.arg(outcome)::text='queued' THEN payload ELSE NULL END,
 available_at=clock_timestamp()+interval '2 seconds'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND operation_id=sqlc.arg(command)::text::uuid
 AND lease=sqlc.arg(receipt)::text::uuid AND state='queued'
 AND (workflow_id='' OR workflow_id=sqlc.arg(workflow)::text);
