-- name: LockSourceCredential :one
SELECT c.id::text FROM datasource_providers c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
AND c.plugin_id=sqlc.arg(plugin) AND c.provider=sqlc.arg(provider) AND c.id=sqlc.arg(id)::text::uuid FOR UPDATE;

-- name: ExistingSourceNames :many
SELECT c.name FROM datasource_providers c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
AND c.plugin_id=sqlc.arg(plugin) AND c.provider=sqlc.arg(provider);

-- name: CreateSourceCredential :exec
INSERT INTO datasource_providers (id,tenant_id,plugin_id,provider,auth_type,name,user_id,encrypted_credentials,
 visibility,is_default,avatar_url,expires_at)
VALUES (sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(plugin),sqlc.arg(provider),
 sqlc.arg(kind),sqlc.arg(name),nullif(sqlc.arg(owner)::text,'')::uuid,sqlc.arg(sealed)::jsonb,
 sqlc.arg(visibility),false,sqlc.arg(avatar)::text,sqlc.arg(expires));

-- name: UpdateSourceCredential :exec
UPDATE datasource_providers SET name=sqlc.arg(name),encrypted_credentials=sqlc.arg(sealed)::jsonb,
 expires_at=sqlc.arg(expires),avatar_url=sqlc.narg(avatar),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id=sqlc.arg(plugin) AND provider=sqlc.arg(provider)
 AND id=sqlc.arg(id)::text::uuid;

-- name: DefaultSourceCredential :exec
UPDATE datasource_providers SET is_default=(id=sqlc.arg(id)::text::uuid),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id=sqlc.arg(plugin) AND provider=sqlc.arg(provider)
 AND is_default<>(id=sqlc.arg(id)::text::uuid);

-- name: DeleteSourceCredential :exec
WITH removed AS (
 DELETE FROM datasource_providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id=sqlc.arg(plugin)
  AND provider=sqlc.arg(provider) AND id=sqlc.arg(id)::text::uuid RETURNING tenant_id,id
)
DELETE FROM credential_permissions p USING removed r WHERE p.tenant_id=r.tenant_id AND p.credential_id=r.id
 AND p.credential_type='datasource_provider';

-- name: SourceClient :one
SELECT coalesce(t.client_params::text,'')::text AS sealed,coalesce(t.enabled,false)::boolean AS enabled,
       coalesce(p.system_credentials::text,'')::text AS system_params
FROM (SELECT sqlc.arg(tenant)::text::uuid AS tenant, sqlc.arg(plugin)::text AS plugin,sqlc.arg(provider)::text AS provider) x
LEFT JOIN datasource_oauth_tenant_params t ON t.tenant_id=x.tenant AND t.plugin_id=x.plugin AND t.provider=x.provider
LEFT JOIN datasource_oauth_params p ON p.plugin_id=x.plugin AND p.provider=x.provider;

-- name: SaveSourceClient :execrows
INSERT INTO datasource_oauth_tenant_params(id,tenant_id,plugin_id,provider,client_params,enabled)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(plugin),sqlc.arg(provider),sqlc.arg(sealed)::jsonb,sqlc.arg(enabled))
ON CONFLICT(tenant_id,plugin_id,provider) DO UPDATE
 SET client_params=EXCLUDED.client_params,enabled=EXCLUDED.enabled,updated_at=now()
WHERE datasource_oauth_tenant_params.client_params=nullif(sqlc.arg(previous)::text,'')::jsonb
  AND datasource_oauth_tenant_params.enabled=sqlc.arg(was_enabled)::boolean;

-- name: RemoveSourceClient :exec
DELETE FROM datasource_oauth_tenant_params WHERE tenant_id=sqlc.arg(tenant)::text::uuid
AND plugin_id=sqlc.arg(plugin) AND provider=sqlc.arg(provider);

-- name: WorkspaceSourceMetadata :many
-- Rank before applying workspace visibility. A hidden personal default does
-- not make a public fallback the configured default.
WITH ranked AS (
 SELECT id, name, auth_type, user_id, visibility,
        (row_number() OVER (ORDER BY is_default DESC, created_at, id) = 1)::boolean AS preferred
 FROM datasource_providers
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id=sqlc.arg(plugin) AND provider=sqlc.arg(provider)
)
SELECT id::text AS id, name, auth_type, preferred FROM ranked
WHERE user_id IS NULL OR visibility='all_team_members';

-- name: RemoveSystemDatasourceClient :exec
DELETE FROM datasource_oauth_params WHERE plugin_id=sqlc.arg(plugin_id) AND provider=sqlc.arg(provider);

-- name: InsertSystemDatasourceClient :one
INSERT INTO datasource_oauth_params(plugin_id,provider,system_credentials)
VALUES(sqlc.arg(plugin_id),sqlc.arg(provider),sqlc.arg(params)) RETURNING id::text;
