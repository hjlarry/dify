-- name: RBACMigrationDatasets :many
SELECT d.tenant_id::text AS tenant, d.id::text AS dataset, d.created_by::text AS actor,
       coalesce(d.permission,'only_me')::text AS permission,
       ARRAY(SELECT DISTINCT p.account_id::text FROM dataset_permissions p
             WHERE d.permission='partial_members' AND p.tenant_id=d.tenant_id
               AND p.dataset_id=d.id AND p.has_permission
             ORDER BY p.account_id::text)::text[] AS accounts
FROM datasets d
WHERE (sqlc.arg(tenant)::text='' OR d.tenant_id=nullif(sqlc.arg(tenant)::text,'')::uuid)
  AND (sqlc.arg(dataset)::text='' OR d.id=nullif(sqlc.arg(dataset)::text,'')::uuid)
  AND (sqlc.arg(after_id)::text='' OR d.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY d.id LIMIT sqlc.arg(page_size)::integer;
