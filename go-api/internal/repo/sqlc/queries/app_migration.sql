-- name: MigrationWorkspaces :many
SELECT t.id::text AS id,t.name,coalesce((
    SELECT a.id::text FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id
    WHERE j.tenant_id=t.id AND j.role='owner' ORDER BY j.created_at,j.id LIMIT 1
),'')::text AS owner_id
FROM tenants t
WHERE (sqlc.arg(workspace_id)::text='' OR t.id=nullif(sqlc.arg(workspace_id)::text,'')::uuid)
  AND (sqlc.arg(workspace_name)::text='' OR t.name=sqlc.arg(workspace_name))
ORDER BY t.name,t.id;

-- name: MigrationApps :many
SELECT a.id::text AS id,a.name,a.mode
FROM apps a
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid
  AND a.mode IN ('workflow','advanced-chat') AND NOT a.is_universal
  AND (sqlc.arg(all_apps)::boolean OR a.id=ANY(sqlc.arg(app_ids)::text[]::uuid[]))
ORDER BY a.name,a.id;

-- name: MigrationToolOptions :many
-- The interactive preview must never read provider credentials or schemas.
SELECT 'api_tool'::text AS kind, p.id::text AS id,p.name,''::text AS alias
FROM tool_api_providers p WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid
UNION ALL
SELECT 'workflow_tool'::text,p.id::text,p.name,''::text
FROM tool_workflow_providers p WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid
UNION ALL
SELECT 'mcp_tool'::text,p.id::text,p.name,p.server_identifier::text
FROM tool_mcp_providers p WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY name,id;

-- name: MigrationOperator :one
SELECT a.id::text AS account_id,a.email,j.role
FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid
  AND CASE WHEN sqlc.arg(email)::text='' THEN j.role='owner' ELSE a.email=sqlc.arg(email) END
ORDER BY j.created_at,j.id LIMIT 1;

-- name: MigrationAppExists :one
SELECT EXISTS(SELECT 1 FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(app)::text::uuid)::boolean AS found;

-- name: MigrationWorkflowToolIDs :many
SELECT p.id::text AS id FROM tool_workflow_providers p
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND
  (p.app_id=sqlc.arg(app)::text::uuid OR p.name=sqlc.arg(name)::text OR p.id::text=sqlc.arg(tool)::text)
LIMIT 2;

-- name: MigrationMCPIDs :many
SELECT p.id::text AS id FROM tool_mcp_providers p
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND
  (p.server_identifier=sqlc.arg(server)::text OR p.id::text=sqlc.arg(tool)::text)
LIMIT 2;

-- name: MigrationWorkflowPublished :one
SELECT (a.workflow_id IS NOT NULL)::boolean AS published
FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
  AND a.mode='workflow' AND NOT a.is_universal;
