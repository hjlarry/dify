-- name: PluginPermissions :one
SELECT install_permission, debug_permission FROM account_plugin_permissions
WHERE tenant_id = sqlc.arg(tenant)::text::uuid;

-- name: StorePluginPermissions :exec
INSERT INTO account_plugin_permissions (id, tenant_id, install_permission, debug_permission)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(tenant)::text::uuid, sqlc.arg(install_permission), sqlc.arg(debug_permission))
ON CONFLICT (tenant_id) DO UPDATE SET install_permission = EXCLUDED.install_permission, debug_permission = EXCLUDED.debug_permission;
