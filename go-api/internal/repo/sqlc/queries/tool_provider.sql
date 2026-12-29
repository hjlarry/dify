-- name: ToolCredentials :many
SELECT c.id::text AS id, c.provider, c.name, c.user_id::text AS owner_id,
       c.is_default, c.credential_type, c.expires_at, c.visibility,
       coalesce(c.encrypted_credentials,'')::text AS sealed,
       ARRAY(SELECT p.account_id::text FROM credential_permissions p
             WHERE p.tenant_id=c.tenant_id AND p.credential_id=c.id
               AND p.credential_type='builtin_tool_provider' AND p.has_permission
             ORDER BY p.account_id)::text[] AS members
FROM tool_builtin_providers c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.provider=ANY(sqlc.arg(providers)::text[])
  AND (sqlc.arg(credential)::text='' OR c.id::text=sqlc.arg(credential)::text)
  AND (c.visibility='all_team_members' OR c.user_id::text=sqlc.arg(actor)::text
       OR (c.visibility='partial_members' AND EXISTS (
          SELECT 1 FROM credential_permissions p WHERE p.tenant_id=c.tenant_id AND p.credential_id=c.id
          AND p.credential_type='builtin_tool_provider' AND p.account_id::text=sqlc.arg(actor)::text AND p.has_permission)))
ORDER BY c.is_default DESC,c.created_at,c.id;

-- name: APIToolProvider :one
SELECT p.name,p.schema,p.schema_type_str,p.tools_str,p.credentials_str,p.description
FROM tool_api_providers p
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.id=sqlc.arg(id)::text::uuid;

-- name: MCPToolProvider :one
SELECT p.id::text AS id,p.name,p.server_identifier,p.server_url,p.authed,p.tools,
       coalesce(p.encrypted_credentials,'')::text AS credentials,
       coalesce(p.encrypted_headers,'')::text AS headers,p.timeout,p.sse_read_timeout,p.identity_mode
FROM tool_mcp_providers p
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND (p.id::text=sqlc.arg(id)::text OR p.server_identifier=sqlc.arg(id)::text)
ORDER BY (p.id::text=sqlc.arg(id)::text) DESC LIMIT 1;

-- name: WorkflowToolProvider :many
SELECT p.app_id::text AS app_id,p.name,p.description,p.parameter_configuration,w.version,w.id::text AS workflow_id,
       w.graph,w.features,w.environment_variables,coalesce(w.kind,'')::text AS kind
FROM tool_workflow_providers p
JOIN apps a ON a.id=p.app_id AND p.tenant_id=a.tenant_id
JOIN workflows w ON w.tenant_id=a.tenant_id AND w.app_id=a.id AND ((p.version<>'' AND w.version=p.version) OR (p.version='' AND w.id=a.workflow_id))
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.id=sqlc.arg(id)::text::uuid
  AND a.status='normal' AND a.mode='workflow' AND w.version<>'draft'
LIMIT 2;

-- name: CreateToolCredential :one
INSERT INTO tool_builtin_providers(tenant_id,provider,name,user_id,encrypted_credentials,visibility,credential_type,expires_at,is_default)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(provider),sqlc.arg(name),sqlc.arg(actor)::text::uuid,
       sqlc.arg(sealed)::text,sqlc.arg(visibility),sqlc.arg(kind)::text,sqlc.arg(expires)::bigint,
       NOT EXISTS(SELECT 1 FROM tool_builtin_providers c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.provider=ANY(sqlc.arg(providers)::text[])))
RETURNING id::text AS id;

-- name: UpdateToolCredential :execrows
UPDATE tool_builtin_providers SET name=sqlc.arg(name),encrypted_credentials=sqlc.arg(sealed)::text,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid
  AND provider=sqlc.arg(provider) AND credential_type='api-key'
  AND coalesce(encrypted_credentials,'')=sqlc.arg(previous)::text;

-- name: DeleteToolCredential :execrows
DELETE FROM tool_builtin_providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=sqlc.arg(id)::text::uuid AND provider=sqlc.arg(provider);

-- name: DeleteToolCredentialPermissions :exec
DELETE FROM credential_permissions WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND credential_id=sqlc.arg(id)::text::uuid AND credential_type='builtin_tool_provider';

-- name: SelectToolCredential :exec
UPDATE tool_builtin_providers SET is_default=(id=sqlc.arg(id)::text::uuid),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND provider=ANY(sqlc.arg(providers)::text[]);

-- name: ToolCredentialNames :many
SELECT id::text AS id,name FROM tool_builtin_providers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND provider=ANY(sqlc.arg(providers)::text[]);

-- name: ToolOAuthClient :one
SELECT encrypted_oauth_params FROM tool_oauth_tenant_clients
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id=sqlc.arg(plugin_id) AND provider=sqlc.arg(provider) AND enabled;

-- name: ToolSystemOAuthClient :one
SELECT encrypted_oauth_params FROM tool_oauth_system_clients
WHERE plugin_id=sqlc.arg(plugin_id) AND provider=sqlc.arg(provider);

-- name: RefreshToolCredential :execrows
UPDATE tool_builtin_providers c SET encrypted_credentials=sqlc.arg(sealed)::text,
    expires_at=sqlc.arg(expires_at),updated_at=now()
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(id)::text::uuid
  AND c.user_id=sqlc.arg(owner_id)::text::uuid AND c.provider=sqlc.arg(provider)
  AND c.credential_type='oauth2' AND c.encrypted_credentials=sqlc.arg(previous)::text
  AND c.expires_at=sqlc.arg(previous_expiration)
  AND (c.visibility='all_team_members' OR c.user_id::text=sqlc.arg(actor)::text
       OR (c.visibility='partial_members' AND EXISTS (
          SELECT 1 FROM credential_permissions p WHERE p.tenant_id=c.tenant_id AND p.credential_id=c.id
          AND p.credential_type='builtin_tool_provider' AND p.account_id::text=sqlc.arg(actor)::text AND p.has_permission)));
