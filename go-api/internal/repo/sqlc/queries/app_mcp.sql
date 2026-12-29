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
