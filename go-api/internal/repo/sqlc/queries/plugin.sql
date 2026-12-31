-- name: PluginPermissions :one
SELECT install_permission, debug_permission FROM account_plugin_permissions
WHERE tenant_id = sqlc.arg(tenant)::text::uuid;

-- name: StorePluginPermissions :exec
INSERT INTO account_plugin_permissions (id, tenant_id, install_permission, debug_permission)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(tenant)::text::uuid, sqlc.arg(install_permission), sqlc.arg(debug_permission))
ON CONFLICT (tenant_id) DO UPDATE SET install_permission = EXCLUDED.install_permission, debug_permission = EXCLUDED.debug_permission;

-- name: PluginAutoUpgrade :one
SELECT strategy_setting,upgrade_time_of_day,upgrade_mode,exclude_plugins,include_plugins
FROM tenant_plugin_auto_upgrade_strategies
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND category=sqlc.arg(category);

-- name: SetPluginAutoUpgrade :exec
INSERT INTO tenant_plugin_auto_upgrade_strategies
    (tenant_id,category,strategy_setting,upgrade_time_of_day,upgrade_mode,exclude_plugins,include_plugins)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(category),sqlc.arg(strategy_setting),
       sqlc.arg(upgrade_time_of_day),sqlc.arg(upgrade_mode),sqlc.arg(exclude_plugins),sqlc.arg(include_plugins))
ON CONFLICT (tenant_id,category) DO UPDATE SET strategy_setting=EXCLUDED.strategy_setting,
    upgrade_time_of_day=EXCLUDED.upgrade_time_of_day,upgrade_mode=EXCLUDED.upgrade_mode,
    exclude_plugins=EXCLUDED.exclude_plugins,include_plugins=EXCLUDED.include_plugins,
    updated_at=CURRENT_TIMESTAMP;

-- name: ExcludePluginUpgrade :exec
-- Merge under the conflict lock so simultaneous exclusions never lose one another.
INSERT INTO tenant_plugin_auto_upgrade_strategies AS s
    (tenant_id,category,strategy_setting,upgrade_time_of_day,upgrade_mode,exclude_plugins,include_plugins)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(category),'fix_only',0,'exclude',
       json_build_array(sqlc.arg(plugin)::text),'[]')
ON CONFLICT (tenant_id,category) DO UPDATE SET
    upgrade_mode=CASE WHEN s.upgrade_mode='all' THEN 'exclude' ELSE s.upgrade_mode END,
    exclude_plugins=CASE
      WHEN s.upgrade_mode='all' THEN EXCLUDED.exclude_plugins
      WHEN s.upgrade_mode='exclude' AND NOT jsonb_exists(s.exclude_plugins::jsonb,sqlc.arg(plugin)::text)
        THEN (s.exclude_plugins::jsonb || EXCLUDED.exclude_plugins::jsonb)::json
      ELSE s.exclude_plugins END,
    include_plugins=CASE WHEN s.upgrade_mode='partial'
        THEN (s.include_plugins::jsonb - sqlc.arg(plugin)::text)::json ELSE s.include_plugins END,
    updated_at=CURRENT_TIMESTAMP;

-- Match a literal plugin prefix. Underscores in plugin names are not wildcards.
-- Model-specific credentials and the provider rows survive an uninstall.
-- name: RemovePluginProviderCredentials :many
WITH forgotten AS (
    DELETE FROM tenant_preferred_model_providers
    WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND starts_with(provider_name,sqlc.arg(prefix)::text)
), removed AS (
    DELETE FROM provider_credentials
    WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND starts_with(provider_name,sqlc.arg(prefix)::text)
    RETURNING id
)
UPDATE providers SET credential_id=NULL,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND starts_with(provider_name,sqlc.arg(prefix)::text)
AND credential_id IN (SELECT id FROM removed)
RETURNING id::text AS id;

-- name: PluginUpgradeCandidateCount :one
SELECT count(*)::bigint FROM (
 SELECT s.tenant_id FROM tenant_plugin_auto_upgrade_strategies s
 GROUP BY s.tenant_id HAVING count(DISTINCT s.category)<sqlc.arg(category_count)::int
 LIMIT nullif(sqlc.arg(max_rows)::int,-1)
) candidates;

-- name: PluginUpgradeCandidates :many
SELECT s.tenant_id::text AS tenant
FROM tenant_plugin_auto_upgrade_strategies s
WHERE (sqlc.arg(after_id)::text='' OR s.tenant_id>nullif(sqlc.arg(after_id)::text,'')::uuid)
GROUP BY s.tenant_id HAVING count(DISTINCT s.category)<sqlc.arg(category_count)::int
ORDER BY s.tenant_id LIMIT sqlc.arg(batch)::int;

-- name: PluginUpgradePolicies :many
SELECT category,strategy_setting,upgrade_time_of_day,upgrade_mode,exclude_plugins,include_plugins
FROM tenant_plugin_auto_upgrade_strategies
WHERE tenant_id=sqlc.arg(tenant)::text::uuid ORDER BY created_at,id;
