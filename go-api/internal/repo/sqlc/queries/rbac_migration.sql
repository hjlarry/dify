-- name: RBACMigrationOwner :one
SELECT j.id::text AS membership,j.account_id::text AS account
FROM tenant_account_joins j
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.role='owner'
ORDER BY j.id LIMIT 1;
