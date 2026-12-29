-- name: ConsoleMCPServer :one
SELECT * FROM app_mcp_servers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid;

-- name: CreateAppMCP :one
INSERT INTO app_mcp_servers(tenant_id,app_id,name,description,server_code,status,parameters)
SELECT a.tenant_id,a.id,a.name,coalesce(nullif(sqlc.arg(description)::text,''),a.description,''),sqlc.arg(server_code)::text,'active',sqlc.arg(parameters)::text
FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.status='normal'
ON CONFLICT (tenant_id,app_id) DO NOTHING
RETURNING *;

-- name: UpdateAppMCP :one
UPDATE app_mcp_servers s SET name=a.name,description=coalesce(nullif(sqlc.arg(description)::text,''),a.description,''),
 parameters=sqlc.arg(parameters)::text,status=coalesce(nullif(sqlc.arg(status)::text,''),s.status),updated_at=now()
FROM apps a WHERE s.app_id=a.id AND s.tenant_id=a.tenant_id AND s.id=sqlc.arg(server)::text::uuid
 AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.status='normal'
RETURNING s.*;

-- name: RotateAppMCP :one
UPDATE app_mcp_servers SET server_code=sqlc.arg(server_code)::text,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
RETURNING *;

-- name: ResolveMCPCode :one
SELECT s.id::text AS server,s.app_id::text AS app,s.tenant_id::text AS tenant
FROM app_mcp_servers s JOIN apps a ON a.tenant_id=s.tenant_id AND a.id=s.app_id
WHERE s.server_code=sqlc.arg(code)::text AND s.status='active' AND a.status='normal'
 AND a.mode IN ('workflow','advanced-chat','chat','agent-chat')
 AND NOT EXISTS(SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.backing_app_id=a.id AND g.scope='workflow_only');

-- name: MCPPublication :one
SELECT a.mode,a.name,s.description,s.parameters,coalesce(w.id::text,'')::text AS workflow,
 coalesce(w.graph,'')::text AS graph,coalesce(m.id::text,'')::text AS model_config,coalesce(m.user_input_form,'[]')::text AS form
FROM app_mcp_servers s JOIN apps a ON a.tenant_id=s.tenant_id AND a.id=s.app_id
LEFT JOIN workflows w ON w.id=a.workflow_id AND w.tenant_id=a.tenant_id AND w.app_id=a.id AND w.version<>'draft'
 AND coalesce(w.kind,'standard') IN ('','standard')
LEFT JOIN app_model_configs m ON m.app_id=a.id AND m.id=a.app_model_config_id
WHERE s.id=sqlc.arg(server)::text::uuid AND s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.app_id=sqlc.arg(app)::text::uuid
 AND s.server_code=sqlc.arg(code)::text AND s.status='active' AND a.status='normal'
 AND a.mode IN ('workflow','advanced-chat','chat','agent-chat')
 AND NOT EXISTS(SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.backing_app_id=a.id AND g.scope='workflow_only');
