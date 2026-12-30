-- name: APIToolCatalog :many
SELECT p.id::text AS id,p.name,p.description,p.icon,p.tools_str,p.credentials_str,
       coalesce(u.name,'Anonymous')::text AS author,
       ARRAY(SELECT b.label_name FROM tool_label_bindings b
             WHERE b.tool_type='api' AND b.tool_id=p.id::text ORDER BY b.label_name)::text[] AS labels
FROM tool_api_providers p
LEFT JOIN accounts u ON u.id=p.user_id
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY p.created_at,p.id;

-- name: WorkflowToolCatalog :many
SELECT p.id::text AS id,p.name,p.label,p.description,p.icon,p.app_id::text AS app_id,
       p.parameter_configuration,w.graph,w.features,coalesce(p.privacy_policy,'')::text AS privacy,p.version,
       coalesce(w.id=a.workflow_id AND p.version<>'',false)::boolean AS synced,coalesce(u.name,'')::text AS author,
       ARRAY(SELECT b.label_name FROM tool_label_bindings b
             WHERE b.tool_type='workflow' AND b.tool_id=p.id::text ORDER BY b.label_name)::text[] AS labels
FROM tool_workflow_providers p
JOIN apps a ON a.tenant_id=p.tenant_id AND a.id=p.app_id
JOIN workflows w ON w.tenant_id=a.tenant_id AND w.app_id=a.id AND
   ((p.version<>'' AND w.version=p.version) OR (p.version='' AND w.id=a.workflow_id))
LEFT JOIN accounts u ON u.id=p.user_id
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
  AND a.mode='workflow' AND w.version<>'draft'
  AND (sqlc.arg(tool)::text='' OR p.id=nullif(sqlc.arg(tool)::text,'')::uuid)
  AND (sqlc.arg(app)::text='' OR p.app_id=nullif(sqlc.arg(app)::text,'')::uuid)
ORDER BY p.created_at,p.id;

-- name: MCPToolCatalog :many
SELECT p.id::text AS id,p.name,p.server_identifier,p.server_url,p.authed,p.tools,
       coalesce(p.encrypted_credentials,'')::text AS credentials,
       coalesce(p.encrypted_headers,'')::text AS headers,
       p.timeout,p.sse_read_timeout,p.identity_mode,
       coalesce(u.name,'Anonymous')::text AS author,
       coalesce(p.icon,'')::text AS icon,extract(epoch FROM p.updated_at)::bigint AS changed,
       EXISTS(SELECT 1 FROM upload_files f WHERE f.tenant_id=p.tenant_id AND f.id::text=p.icon)::boolean AS uploaded
FROM tool_mcp_providers p
LEFT JOIN accounts u ON u.id=p.user_id
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY p.name,p.id;

-- name: LogToolIcons :many
SELECT 'api'::text AS kind,p.id::text AS id,''::text AS alias,p.icon,false::boolean AS uploaded
FROM tool_api_providers p WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.id=ANY(sqlc.arg(ids)::text[]::uuid[])
UNION ALL
SELECT 'workflow',w.id::text,'',w.icon,false FROM tool_workflow_providers w
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.id=ANY(sqlc.arg(ids)::text[]::uuid[])
UNION ALL
SELECT 'mcp',m.id::text,m.server_identifier,coalesce(m.icon,''),
 EXISTS(SELECT 1 FROM upload_files f WHERE f.tenant_id=m.tenant_id AND f.id::text=m.icon)
FROM tool_mcp_providers m WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid
 AND (m.id=ANY(sqlc.arg(ids)::text[]::uuid[]) OR m.server_identifier=ANY(sqlc.arg(aliases)::text[]));

-- name: PublicToolDeclarations :many
-- No account, credential, connection or request-header columns. Both tool
-- formats keep their action list as text, so one malformed row can be skipped.
SELECT 'api'::text AS kind,id::text AS provider,name AS label,description,
       tools_str AS actions,false::boolean AS authed
FROM tool_api_providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid
UNION ALL
SELECT 'mcp'::text,server_identifier,name,''::text,tools,authed
FROM tool_mcp_providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY kind,provider;
