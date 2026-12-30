-- name: StageNetworkCleanup :exec
INSERT INTO go_network_binding_cleanups (tenant_id,app_id)
VALUES (sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid)
ON CONFLICT (tenant_id,app_id) DO UPDATE SET available_at=EXCLUDED.available_at, lease=NULL, attempt=0;

-- name: ClaimNetworkCleanup :one
WITH picked AS (
 SELECT d.tenant_id,d.app_id FROM go_network_binding_cleanups d
 WHERE d.available_at<=clock_timestamp() AND d.attempt<25
 AND NOT EXISTS (SELECT 1 FROM apps a WHERE a.id=d.app_id)
 ORDER BY d.available_at,d.app_id LIMIT 1 FOR UPDATE OF d SKIP LOCKED
)
UPDATE go_network_binding_cleanups d
SET lease=gen_random_uuid(),available_at=clock_timestamp()+interval '1 minute',attempt=d.attempt+1
FROM picked p WHERE d.tenant_id=p.tenant_id AND d.app_id=p.app_id
RETURNING d.tenant_id::text AS tenant,d.app_id::text AS app,d.lease::text AS lease,d.attempt;

-- name: CompleteNetworkCleanup :execrows
DELETE FROM go_network_binding_cleanups
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp();

-- name: RetryNetworkCleanup :execrows
UPDATE go_network_binding_cleanups
SET lease=NULL, available_at=clock_timestamp()+sqlc.arg(delay_seconds)::integer*interval '1 second'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp();
