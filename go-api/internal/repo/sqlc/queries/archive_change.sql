-- name: LockHistoryBundle :one
SELECT b.id::text AS id FROM workflow_run_archive_bundles b
 WHERE b.id=sqlc.arg(catalog)::text::uuid AND b.tenant_id=sqlc.arg(tenant)::text::uuid
 AND b.year=sqlc.arg(archive_year)::int AND b.month=sqlc.arg(archive_month)::int
 AND b.shard=sqlc.arg(shard)::text AND b.bundle_id=sqlc.arg(bundle)::text
 AND b.workflow_run_count=sqlc.arg(runs)::int AND b.row_count=sqlc.arg(rows)::bigint
 AND b.archive_bytes=sqlc.arg(bytes)::bigint AND b.archived_at=sqlc.arg(archived_at)::timestamp
 AND b.deletion_status IS NULL FOR UPDATE;

-- name: HistoryBlocked :one
WITH owners AS (
 SELECT (value->>'id')::uuid AS id,(value->>'app_id')::uuid AS app_id FROM jsonb_array_elements(sqlc.arg(owners)::jsonb)
), locked AS MATERIALIZED (
 SELECT j.* FROM go_workflow_jobs j WHERE j.run_id=ANY(sqlc.arg(ids)::text[]::uuid[]) ORDER BY j.run_id FOR UPDATE
)
SELECT (EXISTS(SELECT FROM locked j LEFT JOIN owners o ON j.run_id=o.id
 WHERE j.state<>'finished' OR j.effect_pending OR j.tenant_id<>sqlc.arg(tenant)::text::uuid
 OR j.app_id IS DISTINCT FROM o.app_id)
 OR EXISTS(SELECT FROM go_workflow_form_mail WHERE run_id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND failed_at IS NULL)
 OR EXISTS(SELECT FROM agent_calls k WHERE k.terminal_at IS NULL AND
     (k.parent_run_id=ANY(sqlc.arg(ids)::text[]::uuid[]) OR k.root_run_id=ANY(sqlc.arg(ids)::text[]::uuid[])))
 OR EXISTS(SELECT FROM go_message_tasks t JOIN messages m ON t.message_id=m.id
     WHERE m.workflow_run_id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND t.expires_at>now())
 OR EXISTS(SELECT FROM go_app_deletions WHERE app_id=ANY(sqlc.arg(apps)::text[]::uuid[]) AND tenant_id=sqlc.arg(tenant)::text::uuid)
 OR EXISTS(SELECT FROM apps WHERE id=ANY(sqlc.arg(apps)::text[]::uuid[]) AND tenant_id<>sqlc.arg(tenant)::text::uuid)
)::boolean AS blocked;

-- The payload and transient event stream are not historical records.
-- name: RemoveArchivedJobs :exec
DELETE FROM go_workflow_jobs WHERE run_id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND tenant_id=sqlc.arg(tenant)::text::uuid AND state='finished' AND NOT effect_pending;

-- name: RemoveArchivedRuns :execrows
DELETE FROM workflow_runs WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: RestoreArchivedRuns :execrows
INSERT INTO workflow_runs SELECT (r).* FROM json_populate_recordset(NULL::workflow_runs,sqlc.arg(records)::json) AS r;

-- name: RemoveArchivedAppLogs :execrows
DELETE FROM workflow_app_logs WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: RestoreArchivedAppLogs :execrows
INSERT INTO workflow_app_logs SELECT (r).* FROM json_populate_recordset(NULL::workflow_app_logs,sqlc.arg(records)::json) AS r;

-- name: RemoveArchivedNodes :execrows
DELETE FROM workflow_node_executions WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: RestoreArchivedNodes :execrows
INSERT INTO workflow_node_executions SELECT (r).* FROM json_populate_recordset(NULL::workflow_node_executions,sqlc.arg(records)::json) AS r;

-- name: RemoveArchivedOffloads :execrows
DELETE FROM workflow_node_execution_offload WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: RestoreArchivedOffloads :execrows
INSERT INTO workflow_node_execution_offload SELECT (r).* FROM json_populate_recordset(NULL::workflow_node_execution_offload,sqlc.arg(records)::json) AS r;

-- name: RemoveArchivedPauses :execrows
DELETE FROM workflow_pauses WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: RestoreArchivedPauses :execrows
INSERT INTO workflow_pauses SELECT (r).* FROM json_populate_recordset(NULL::workflow_pauses,sqlc.arg(records)::json) AS r;

-- name: RemoveArchivedPauseReasons :execrows
DELETE FROM workflow_pause_reasons WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: RestoreArchivedPauseReasons :execrows
INSERT INTO workflow_pause_reasons SELECT (r).* FROM json_populate_recordset(NULL::workflow_pause_reasons,sqlc.arg(records)::json) AS r;

-- name: RemoveArchivedTriggerLogs :execrows
DELETE FROM workflow_trigger_logs WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: RestoreArchivedTriggerLogs :execrows
INSERT INTO workflow_trigger_logs SELECT (r).* FROM json_populate_recordset(NULL::workflow_trigger_logs,sqlc.arg(records)::json) AS r;

-- name: MismatchedHistoryShards :one
SELECT EXISTS(
 SELECT FROM workflow_run_archive_bundles
 WHERE year=sqlc.arg(archive_year)::int AND month=sqlc.arg(archive_month)::int
 AND (coalesce(cardinality(sqlc.arg(tenants)::text[]),0)=0 OR tenant_id=ANY(sqlc.arg(tenants)::text[]::uuid[]))
 AND deletion_status IS NULL AND shard<>ALL(sqlc.arg(expected)::text[])
)::boolean AS invalid;
