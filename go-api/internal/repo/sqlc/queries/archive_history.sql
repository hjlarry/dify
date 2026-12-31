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

-- Do not resurrect a month already marked for owner deletion. Use the
-- same row order as RequestArchiveDeletion.
-- name: RegisterHistoryArchive :execrows
WITH locked AS MATERIALIZED (
 SELECT id, deletion_status FROM workflow_run_archive_bundles
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND year=sqlc.arg(archive_year)::int AND month=sqlc.arg(archive_month)::int
 ORDER BY id FOR UPDATE
)
INSERT INTO workflow_run_archive_bundles AS target
 (tenant_id,year,month,shard,bundle_id,workflow_run_count,row_count,archive_bytes,archived_at)
SELECT sqlc.arg(tenant)::text::uuid,sqlc.arg(archive_year)::int,sqlc.arg(archive_month)::int,
 sqlc.arg(shard)::text,sqlc.arg(bundle)::text,sqlc.arg(runs)::int,sqlc.arg(rows)::bigint,sqlc.arg(bytes)::bigint,sqlc.arg(archived_at)::timestamp
WHERE NOT EXISTS(SELECT 1 FROM locked WHERE deletion_status IS NOT NULL)
ON CONFLICT (tenant_id,year,month,shard,bundle_id) DO UPDATE SET
 workflow_run_count=excluded.workflow_run_count,row_count=excluded.row_count,archive_bytes=excluded.archive_bytes,
 archived_at=excluded.archived_at,updated_at=CURRENT_TIMESTAMP
WHERE target.deletion_status IS NULL;

-- A saved cursor may be gone after permanent archive deletion.
-- name: HistoryCursorOutsideScope :one
SELECT EXISTS(
 SELECT 1 FROM workflow_run_archive_bundles a WHERE a.id=sqlc.arg(cursor_id)::text::uuid AND (
 a.year<>sqlc.arg(archive_year)::int OR a.month<>sqlc.arg(archive_month)::int OR
 (coalesce(cardinality(sqlc.arg(tenants)::text[]),0)>0 AND a.tenant_id<>ALL(sqlc.arg(tenants)::text[]::uuid[])) OR
 (sqlc.arg(shard)::text<>'' AND a.shard<>sqlc.arg(shard)::text))
)::boolean AS outside;

-- name: HistoryArchivePage :many
SELECT a.id::text AS id,a.tenant_id::text AS tenant,a.shard,a.bundle_id,a.workflow_run_count,a.row_count,a.archive_bytes,a.archived_at
FROM workflow_run_archive_bundles a
WHERE a.year=sqlc.arg(archive_year)::int AND a.month=sqlc.arg(archive_month)::int AND a.deletion_status IS NULL
 AND (coalesce(cardinality(sqlc.arg(tenants)::text[]),0)=0 OR a.tenant_id=ANY(sqlc.arg(tenants)::text[]::uuid[]))
 AND (sqlc.arg(shard)::text='' OR a.shard=sqlc.arg(shard)::text)
 AND (sqlc.arg(cursor_id)::text='' OR a.id>nullif(sqlc.arg(cursor_id)::text,'')::uuid)
ORDER BY a.id LIMIT sqlc.arg(batch)::int;

-- name: PlanHistoryArchive :many
WITH candidates AS MATERIALIZED (
 SELECT id,tenant_id FROM workflow_runs
 WHERE type='workflow' AND status IN ('succeeded','failed','partial-succeeded','stopped')
 AND created_at>=sqlc.arg(start_at)::timestamp AND created_at<sqlc.arg(before_at)::timestamp
), runs AS (
 SELECT tenant_id,count(*) AS total FROM candidates GROUP BY tenant_id
), nodes AS (
 SELECT c.tenant_id,count(*) AS total FROM candidates c
 JOIN workflow_node_executions n ON n.workflow_run_id=c.id AND n.tenant_id=c.tenant_id
 GROUP BY c.tenant_id
)
SELECT r.tenant_id::text AS tenant,r.total::bigint AS runs,coalesce(n.total,0)::bigint AS nodes
FROM runs r LEFT JOIN nodes n ON n.tenant_id=r.tenant_id ORDER BY r.tenant_id;
