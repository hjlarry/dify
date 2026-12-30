-- Administration requests identify a specific workspace and credential.
-- Console visibility filters stay in ListProviderCredentials.
-- name: LockEnterpriseProviderCredential :one
SELECT c.id::text AS id FROM provider_credentials c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(credential)::text::uuid
 AND c.provider_name=ANY(sqlc.arg(names)::text[])
FOR SHARE;

-- name: LockEnterpriseModelCredential :one
SELECT c.id::text AS id FROM provider_model_credentials c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(credential)::text::uuid
 AND c.provider_name=ANY(sqlc.arg(names)::text[])
 AND c.model_name=sqlc.arg(model)::text AND c.model_type=ANY(sqlc.arg(types)::text[])
FOR SHARE;

-- name: RuntimeProviderCredential :one
SELECT encrypted_config FROM provider_credentials
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(credential)::text::uuid
 AND provider_name=ANY(sqlc.arg(names)::text[]);

-- name: RuntimeBuiltinCredential :one
SELECT credential_type,coalesce(encrypted_credentials,'')::text AS sealed FROM tool_builtin_providers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(credential)::text::uuid
 AND provider=sqlc.arg(provider)::text;
