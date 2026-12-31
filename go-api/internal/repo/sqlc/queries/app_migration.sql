-- name: MigrationWorkspaces :many
SELECT t.id::text AS id,t.name,coalesce((
    SELECT a.id::text FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id
    WHERE j.tenant_id=t.id AND j.role='owner' ORDER BY j.created_at,j.id LIMIT 1
),'')::text AS owner_id
FROM tenants t
WHERE (sqlc.arg(workspace_id)::text='' OR t.id=nullif(sqlc.arg(workspace_id)::text,'')::uuid)
  AND (sqlc.arg(workspace_name)::text='' OR t.name=sqlc.arg(workspace_name))
ORDER BY t.name,t.id;

-- name: MigrationApps :many
SELECT a.id::text AS id,a.name,a.mode
FROM apps a
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid
  AND a.mode IN ('workflow','advanced-chat') AND NOT a.is_universal
  AND (sqlc.arg(all_apps)::boolean OR a.id=ANY(sqlc.arg(app_ids)::text[]::uuid[]))
ORDER BY a.name,a.id;
