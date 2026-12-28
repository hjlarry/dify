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
