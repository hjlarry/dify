-- name: ArchiveCandidates :many
SELECT r.tenant_id::text AS tenant, r.id::text AS id, r.created_at
FROM workflow_runs r
WHERE r.type='workflow' AND r.status IN ('succeeded','failed','partial-succeeded','stopped')
 AND r.created_at>=sqlc.arg(start_at)::timestamp AND r.created_at<sqlc.arg(before_at)::timestamp
 AND (coalesce(cardinality(sqlc.arg(tenants)::text[]),0)=0 OR r.tenant_id=ANY(sqlc.arg(tenants)::text[]::uuid[]))
 AND (coalesce(cardinality(sqlc.arg(prefixes)::text[]),0)=0 OR left(r.tenant_id::text,1)=ANY(sqlc.arg(prefixes)::text[]))
 AND ((get_byte(uuid_send(r.id),15) & 15) % sqlc.arg(shards)::int)=sqlc.arg(shard)::int
 AND (r.created_at,r.id)>(sqlc.arg(cursor_at)::timestamp,sqlc.arg(cursor_id)::text::uuid)
ORDER BY r.created_at,r.id LIMIT sqlc.arg(batch)::int;

-- Select the entire live scope in one MVCC snapshot. Include primary keys
-- from the manifest too, even when a parent is absent or a link has changed.
-- name: ArchiveHistoryRows :many
WITH nodes AS MATERIALIZED (
 SELECT n.* FROM workflow_node_executions n
 WHERE n.workflow_run_id=ANY(sqlc.arg(runs)::text[]::uuid[]) OR n.id=ANY(sqlc.arg(nodes)::text[]::uuid[])
), pauses AS MATERIALIZED (
 SELECT p.* FROM workflow_pauses p
 WHERE p.workflow_run_id=ANY(sqlc.arg(runs)::text[]::uuid[]) OR p.id=ANY(sqlc.arg(pauses)::text[]::uuid[])
)
SELECT 'workflow_runs'::text AS table_name,row_to_json(r)::text AS body FROM workflow_runs r WHERE r.id=ANY(sqlc.arg(runs)::text[]::uuid[])
UNION ALL SELECT 'workflow_app_logs',row_to_json(l)::text FROM workflow_app_logs l
 WHERE l.workflow_run_id=ANY(sqlc.arg(runs)::text[]::uuid[]) OR l.id=ANY(sqlc.arg(logs)::text[]::uuid[])
UNION ALL SELECT 'workflow_node_executions',row_to_json(n)::text FROM nodes n
UNION ALL SELECT 'workflow_node_execution_offload',row_to_json(o)::text FROM workflow_node_execution_offload o
 WHERE o.node_execution_id IN (SELECT id FROM nodes) OR o.node_execution_id=ANY(sqlc.arg(nodes)::text[]::uuid[]) OR o.id=ANY(sqlc.arg(offloads)::text[]::uuid[])
UNION ALL SELECT 'workflow_pauses',row_to_json(p)::text FROM pauses p
UNION ALL SELECT 'workflow_pause_reasons',row_to_json(x)::text FROM workflow_pause_reasons x
 WHERE x.pause_id IN (SELECT id FROM pauses) OR x.pause_id=ANY(sqlc.arg(pauses)::text[]::uuid[]) OR x.id=ANY(sqlc.arg(reasons)::text[]::uuid[])
UNION ALL SELECT 'workflow_trigger_logs',row_to_json(t)::text FROM workflow_trigger_logs t
 WHERE t.workflow_run_id=ANY(sqlc.arg(runs)::text[]::uuid[]) OR t.id=ANY(sqlc.arg(triggers)::text[]::uuid[]);
