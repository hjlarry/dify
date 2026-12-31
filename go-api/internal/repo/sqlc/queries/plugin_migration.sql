-- name: PluginMigrationTenants :many
SELECT t.id::text AS tenant,t.created_at FROM tenants t
WHERE t.created_at>=timestamp '2023-04-03 08:59:24' AND t.created_at<=sqlc.arg(until_time)::timestamp
 AND (sqlc.arg(after_id)::text='' OR (t.created_at,t.id)>(sqlc.arg(after_time)::timestamp,nullif(sqlc.arg(after_id)::text,'')::uuid))
ORDER BY t.created_at,t.id LIMIT 100;

-- name: PluginMigrationProviders :many
SELECT provider_name AS name,false AS tool FROM providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid
UNION SELECT provider_name,false FROM provider_models WHERE tenant_id=sqlc.arg(tenant)::text::uuid
UNION SELECT provider_name,false FROM provider_orders WHERE tenant_id=sqlc.arg(tenant)::text::uuid
UNION SELECT provider_name,false FROM tenant_default_models WHERE tenant_id=sqlc.arg(tenant)::text::uuid
UNION SELECT provider_name,false FROM tenant_preferred_model_providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid
UNION SELECT provider_name,false FROM provider_model_settings WHERE tenant_id=sqlc.arg(tenant)::text::uuid
UNION SELECT provider,true FROM tool_builtin_providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PluginMigrationGraphs :many
SELECT w.id::text AS id,w.graph FROM workflows w
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.type IN ('workflow','chat')
 AND (sqlc.arg(after_id)::text='' OR w.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY w.id LIMIT 32;

-- name: PluginMigrationAgents :many
SELECT a.id::text AS id,a.mode,coalesce(m.agent_mode,'')::text AS settings
FROM apps a JOIN app_model_configs m ON m.app_id=a.id AND m.id=a.app_model_config_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.mode IN ('agent-chat','chat','workflow','advanced-chat')
 AND (sqlc.arg(after_id)::text='' OR a.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY a.id LIMIT 100;

-- name: CountPluginMigrationTargets :one
SELECT count(*)::bigint FROM tenants WHERE id=ANY(sqlc.arg(tenants)::text[]::uuid[]);
