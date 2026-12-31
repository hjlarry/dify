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
