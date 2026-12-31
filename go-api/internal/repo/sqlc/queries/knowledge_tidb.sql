-- name: WorkspaceTiDB :many
SELECT id::text AS id,cluster_id,status,active,account,password,coalesce(qdrant_endpoint,'')::text AS endpoint
FROM tidb_auth_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid LIMIT 2;

-- name: ClaimTiDB :one
WITH available AS (
 SELECT b.id FROM tidb_auth_bindings b WHERE b.tenant_id IS NULL AND NOT b.active AND b.status='ACTIVE'
 AND b.account<>'' AND b.password<>'' AND (coalesce(b.qdrant_endpoint,'')<>'' OR sqlc.arg(fallback)::boolean)
 ORDER BY b.created_at,b.id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE tidb_auth_bindings b SET tenant_id=sqlc.arg(tenant)::text::uuid,active=true
FROM available WHERE b.id=available.id RETURNING b.id::text AS id;

-- name: ReserveTiDB :exec
INSERT INTO tidb_auth_bindings(id,tenant_id,cluster_id,cluster_name,active,status,account,password)
 VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,'',sqlc.arg(name),true,'CREATING','',sqlc.arg(password));

-- name: RecordTiDBCreation :execrows
UPDATE tidb_auth_bindings SET cluster_id=sqlc.arg(cluster)::text, status=CASE WHEN sqlc.arg(cluster)::text='' THEN 'FAILED' ELSE 'CREATING' END
WHERE id=sqlc.arg(id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND active AND status='CREATING' AND cluster_id='';

-- name: ActivateTiDB :execrows
UPDATE tidb_auth_bindings SET status='ACTIVE',account=sqlc.arg(account),qdrant_endpoint=sqlc.arg(endpoint)::text
WHERE id=sqlc.arg(id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND active AND cluster_id=sqlc.arg(cluster)::text AND status='CREATING';

-- name: LockTiDBReserve :exec
SELECT pg_advisory_xact_lock(hashtextextended('idle-tidb-clusters',0));

-- name: CountIdleTiDB :one
SELECT count(*) FROM tidb_auth_bindings WHERE active=false;

-- name: ReserveIdleTiDB :exec
INSERT INTO tidb_auth_bindings(id,tenant_id,cluster_id,cluster_name,active,status,account,password)
VALUES(sqlc.arg(id)::text::uuid,NULL,'',sqlc.arg(name),false,'CREATING','root',sqlc.arg(password));

-- name: SetIdleTiDBCluster :execrows
UPDATE tidb_auth_bindings
SET cluster_id=sqlc.arg(cluster)::text,qdrant_endpoint=nullif(sqlc.arg(endpoint)::text,''),
    status=CASE WHEN sqlc.arg(cluster)::text='' THEN 'FAILED' ELSE 'CREATING' END
WHERE id=sqlc.arg(id)::text::uuid AND cluster_name=sqlc.arg(name)::text AND tenant_id IS NULL
 AND NOT active AND status='CREATING' AND cluster_id='';

-- name: PendingIdleTiDB :many
SELECT id::text AS id,cluster_id,coalesce(qdrant_endpoint,'')::text AS endpoint
FROM tidb_auth_bindings
WHERE id>sqlc.arg(cursor_id)::text::uuid AND tenant_id IS NULL AND NOT active AND status='CREATING' AND cluster_id<>''
ORDER BY id LIMIT 20;

-- name: SetIdleTiDBStatus :exec
UPDATE tidb_auth_bindings
SET account=sqlc.arg(account)::text,qdrant_endpoint=nullif(sqlc.arg(endpoint)::text,''),
    status=CASE WHEN sqlc.arg(endpoint)::text='' THEN 'CREATING' ELSE 'ACTIVE' END
WHERE id=sqlc.arg(id)::text::uuid AND cluster_id=sqlc.arg(cluster)::text
 AND tenant_id IS NULL AND NOT active AND status='CREATING';
