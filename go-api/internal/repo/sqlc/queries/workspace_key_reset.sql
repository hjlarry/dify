-- name: LockWorkspaceKeyReset :exec
LOCK TABLE tenants,providers,provider_models,tool_builtin_providers,tool_api_providers,tool_mcp_providers
 IN SHARE ROW EXCLUSIVE MODE;

-- name: WorkspaceKeyResetTargets :many
SELECT id::text AS id,coalesce(encrypt_public_key,'')::text AS public_key FROM tenants ORDER BY id;

-- name: ResetWorkspaceKey :execrows
UPDATE tenants SET encrypt_public_key=sqlc.arg(public_key)::text, updated_at=now()
 WHERE id=sqlc.arg(tenant)::text::uuid;

-- Leave system providers, detached records and unrelated credentials alone.
-- name: ResetWorkspaceProviders :exec
WITH custom AS (
 DELETE FROM providers WHERE provider_type='custom' AND tenant_id IN (SELECT id FROM tenants)
), models AS (
 DELETE FROM provider_models WHERE tenant_id IN (SELECT id FROM tenants)
), builtin AS (
 DELETE FROM tool_builtin_providers WHERE tenant_id IN (SELECT id FROM tenants)
), api_tools AS (
 DELETE FROM tool_api_providers WHERE tenant_id IN (SELECT id FROM tenants)
)
DELETE FROM tool_mcp_providers WHERE tenant_id IN (SELECT id FROM tenants);
