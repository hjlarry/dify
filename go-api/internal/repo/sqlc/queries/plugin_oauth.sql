-- name: ReadToolClient :one
SELECT coalesce(c.id::text,'')::text AS client_id, coalesce(c.enabled,false)::boolean AS enabled,
 coalesce(c.encrypted_oauth_params,'')::text AS sealed, coalesce(s.encrypted_oauth_params,'')::text AS system_params,
 coalesce(s.id::text,'')::text AS system_id
FROM (SELECT 1 AS anchor) AS base
LEFT JOIN tool_oauth_tenant_clients c
 ON c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.plugin_id=sqlc.arg(plugin_id) AND c.provider=sqlc.arg(provider)
LEFT JOIN tool_oauth_system_clients s
 ON s.plugin_id=sqlc.arg(plugin_id) AND s.provider=sqlc.arg(provider);

-- name: SaveToolClient :execrows
INSERT INTO tool_oauth_tenant_clients(id,tenant_id,plugin_id,provider,enabled,encrypted_oauth_params)
VALUES (sqlc.arg(client_id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(plugin_id),sqlc.arg(provider),sqlc.arg(enabled),sqlc.arg(sealed))
ON CONFLICT (tenant_id,plugin_id,provider) DO NOTHING;

-- name: ChangeToolClient :execrows
UPDATE tool_oauth_tenant_clients SET enabled=sqlc.arg(enabled),encrypted_oauth_params=sqlc.arg(sealed)
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id=sqlc.arg(plugin_id) AND provider=sqlc.arg(provider)
 AND id=sqlc.arg(client_id)::text::uuid AND enabled=sqlc.arg(previous_enabled)::boolean AND encrypted_oauth_params=sqlc.arg(previous_sealed)::text;

-- name: RemoveToolClient :one
DELETE FROM tool_oauth_tenant_clients WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id=sqlc.arg(plugin_id) AND provider=sqlc.arg(provider)
RETURNING id::text AS client_id;

-- name: ReadTriggerClient :one
SELECT coalesce(c.id::text,'')::text AS client_id, coalesce(c.enabled,false)::boolean AS enabled,
 coalesce(c.encrypted_oauth_params,'')::text AS sealed, coalesce(s.encrypted_oauth_params,'')::text AS system_params,
 coalesce(s.id::text,'')::text AS system_id
FROM (SELECT 1 AS anchor) AS base
LEFT JOIN trigger_oauth_tenant_clients c
 ON c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.plugin_id=sqlc.arg(plugin_id) AND c.provider=sqlc.arg(provider)
LEFT JOIN trigger_oauth_system_clients s
 ON s.plugin_id=sqlc.arg(plugin_id) AND s.provider=sqlc.arg(provider);

-- name: SaveTriggerClient :execrows
INSERT INTO trigger_oauth_tenant_clients(id,tenant_id,plugin_id,provider,enabled,encrypted_oauth_params)
VALUES (sqlc.arg(client_id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(plugin_id),sqlc.arg(provider),sqlc.arg(enabled),sqlc.arg(sealed))
ON CONFLICT (tenant_id,plugin_id,provider) DO NOTHING;

-- name: ChangeTriggerClient :execrows
UPDATE trigger_oauth_tenant_clients SET enabled=sqlc.arg(enabled),encrypted_oauth_params=sqlc.arg(sealed), updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id=sqlc.arg(plugin_id) AND provider=sqlc.arg(provider)
 AND id=sqlc.arg(client_id)::text::uuid AND enabled=sqlc.arg(previous_enabled)::boolean AND encrypted_oauth_params=sqlc.arg(previous_sealed)::text;

-- name: RemoveTriggerClient :one
DELETE FROM trigger_oauth_tenant_clients WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id=sqlc.arg(plugin_id) AND provider=sqlc.arg(provider)
RETURNING id::text AS client_id;

-- name: DisconnectOAuthClient :execrows
UPDATE end_user_connections AS c
SET status='reconnect_required', encrypted_credentials='', expires_at=NULL, revision=c.revision+1, updated_at=now()
WHERE c.provider=sqlc.arg(provider)
 AND c.credential_type='oauth2' AND c.oauth_client_configuration_id=sqlc.arg(client_id)::text::uuid
 AND ((sqlc.arg(platform)::boolean AND c.oauth_client_source='platform')
   OR (NOT sqlc.arg(platform)::boolean AND c.oauth_client_source='workspace'
       AND c.tenant_id=nullif(sqlc.arg(tenant)::text,'')::uuid));

-- name: ClearAppClientChoices :exec
DELETE FROM app_connections AS choice USING end_user_connections AS c
WHERE choice.connection_id=c.id AND choice.tenant_id=c.tenant_id AND c.provider=sqlc.arg(provider)
 AND c.credential_type='oauth2' AND c.oauth_client_configuration_id=sqlc.arg(client_id)::text::uuid
 AND ((sqlc.arg(platform)::boolean AND c.oauth_client_source='platform')
   OR (NOT sqlc.arg(platform)::boolean AND c.oauth_client_source='workspace'
       AND c.tenant_id=nullif(sqlc.arg(tenant)::text,'')::uuid));

-- name: ClearSessionClientChoices :exec
DELETE FROM session_connections AS choice USING end_user_connections AS c
WHERE choice.connection_id=c.id AND choice.tenant_id=c.tenant_id AND c.provider=sqlc.arg(provider)
 AND c.credential_type='oauth2' AND c.oauth_client_configuration_id=sqlc.arg(client_id)::text::uuid
 AND ((sqlc.arg(platform)::boolean AND c.oauth_client_source='platform')
   OR (NOT sqlc.arg(platform)::boolean AND c.oauth_client_source='workspace'
       AND c.tenant_id=nullif(sqlc.arg(tenant)::text,'')::uuid));

-- name: InsertSystemToolClient :one
INSERT INTO tool_oauth_system_clients(plugin_id,provider,encrypted_oauth_params)
VALUES(sqlc.arg(plugin_id),sqlc.arg(provider),sqlc.arg(sealed))
ON CONFLICT(plugin_id,provider) DO NOTHING RETURNING id::text;

-- name: ChangeSystemToolClient :exec
UPDATE tool_oauth_system_clients SET encrypted_oauth_params=sqlc.arg(sealed)
WHERE id=sqlc.arg(id)::text::uuid;

-- name: RemoveSystemTriggerClient :exec
DELETE FROM trigger_oauth_system_clients WHERE plugin_id=sqlc.arg(plugin_id) AND provider=sqlc.arg(provider);

-- name: InsertSystemTriggerClient :one
INSERT INTO trigger_oauth_system_clients(plugin_id,provider,encrypted_oauth_params)
VALUES(sqlc.arg(plugin_id),sqlc.arg(provider),sqlc.arg(sealed)) RETURNING id::text;
