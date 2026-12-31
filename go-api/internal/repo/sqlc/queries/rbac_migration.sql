-- name: RBACMigrationOwner :one
SELECT j.id::text AS membership,j.account_id::text AS account
FROM tenant_account_joins j
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.role='owner'
ORDER BY j.id LIMIT 1;

-- name: RBACMigrationMembers :many
SELECT j.id::text AS membership,j.tenant_id::text AS tenant,j.account_id::text AS account,j.role
FROM tenant_account_joins j
WHERE (sqlc.arg(tenant)::text='' OR j.tenant_id=nullif(sqlc.arg(tenant)::text,'')::uuid)
 AND (sqlc.arg(after_join)::text='' OR (j.tenant_id,j.id)>(nullif(sqlc.arg(after_tenant)::text,'')::uuid,nullif(sqlc.arg(after_join)::text,'')::uuid))
ORDER BY j.tenant_id,j.id LIMIT sqlc.arg(page_size)::int;

-- name: RBACMigrationResources :many
SELECT r.tenant_id::text AS tenant,r.id::text AS resource,coalesce(r.maintainer::text,'')::text AS actor
FROM (
  SELECT id,tenant_id,maintainer FROM apps WHERE sqlc.arg(kind)::text='app'
  UNION ALL
  SELECT id,tenant_id,maintainer FROM datasets WHERE sqlc.arg(kind)::text='dataset'
) r
WHERE (sqlc.arg(tenant)::text='' OR r.tenant_id=nullif(sqlc.arg(tenant)::text,'')::uuid)
  AND (sqlc.arg(resource)::text='' OR r.id=nullif(sqlc.arg(resource)::text,'')::uuid)
  AND (sqlc.arg(after_id)::text='' OR r.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY r.id LIMIT sqlc.arg(page_size)::integer;

-- name: RBACMigrationTenants :many
SELECT id::text AS tenant FROM tenants
WHERE (sqlc.arg(after_id)::text='' OR id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY id LIMIT sqlc.arg(page_size)::integer;

-- name: RBACMigrationAgents :many
SELECT id::text AS agent,coalesce(created_by::text,'')::text AS creator,
       coalesce(backing_app_id::text,'')::text AS backing_app
FROM agents
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND status<>'archived'
  AND (sqlc.arg(after_id)::text='' OR id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY id LIMIT sqlc.arg(page_size)::integer;
