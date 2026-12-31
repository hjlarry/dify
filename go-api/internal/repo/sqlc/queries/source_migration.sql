-- name: LegacySourceWorkspaces :many
SELECT t.id::text AS tenant, b.provider::text AS provider
FROM (
 SELECT tenant_id,'notion_datasource'::text AS provider FROM data_source_oauth_bindings WHERE provider='notion'
 UNION
 SELECT tenant_id,provider::text FROM data_source_api_key_auth_bindings WHERE provider IN ('firecrawl','jinareader')
) b JOIN tenants t ON t.id=b.tenant_id
WHERE (t.id,b.provider)>(sqlc.arg(after_tenant)::text::uuid,sqlc.arg(after_provider)::text)
ORDER BY t.id,b.provider LIMIT 300;

-- name: LegacySourcePublicKey :one
SELECT coalesce(encrypt_public_key,'')::text AS public_key FROM tenants
WHERE id=sqlc.arg(tenant)::text::uuid FOR SHARE;

-- name: LegacyNotionBindings :many
SELECT id::text AS id,access_token,source_info::text AS info FROM data_source_oauth_bindings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND provider='notion' ORDER BY created_at,id FOR SHARE;

-- name: LegacyWebsiteBindings :many
SELECT id::text AS id,coalesce(credentials,'')::text AS sealed FROM data_source_api_key_auth_bindings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND provider=sqlc.arg(provider) ORDER BY created_at,id FOR SHARE;

-- name: InsertMigratedCredential :exec
INSERT INTO datasource_providers (id,tenant_id,plugin_id,provider,auth_type,name,encrypted_credentials,
 is_default,avatar_url,expires_at,created_at)
VALUES (sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(plugin),sqlc.arg(provider),
 sqlc.arg(kind),sqlc.arg(name),sqlc.arg(sealed)::jsonb,false,sqlc.arg(avatar)::text,-1,clock_timestamp());
