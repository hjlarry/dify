-- name: EnqueuePluginDefaults :exec
INSERT INTO go_plugin_defaults(tenant_id,plugin_ids)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(plugin_ids)::text[])
ON CONFLICT (tenant_id) DO NOTHING;
