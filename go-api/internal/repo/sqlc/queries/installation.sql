-- name: CommunityInstance :one
SELECT version,setup_at,coalesce(instance_id,'')::text AS instance,
 (install_reported_at IS NOT NULL)::boolean AS reported,last_heartbeat_at
FROM dify_setups ORDER BY setup_at,version LIMIT 1;

-- name: AssignInstance :one
UPDATE dify_setups SET instance_id=coalesce(nullif(instance_id,''),sqlc.arg(instance)::text)
WHERE version=sqlc.arg(version)::text RETURNING instance_id::text AS instance;

-- name: RecordInstanceEvent :exec
UPDATE dify_setups SET
 install_reported_at=CASE WHEN sqlc.arg(install)::boolean THEN coalesce(install_reported_at,sqlc.arg(at_)::timestamp) ELSE install_reported_at END,
 last_heartbeat_at=CASE WHEN sqlc.arg(install)::boolean THEN last_heartbeat_at ELSE greatest(last_heartbeat_at,sqlc.arg(at_)::timestamp) END
WHERE version=sqlc.arg(version)::text AND instance_id=sqlc.arg(instance)::text;
