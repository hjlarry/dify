-- name: MCPConfiguration :one
SELECT p.id::text AS id,p.name,p.server_identifier,p.server_url,p.server_url_hash,p.authed,p.tools,
       coalesce(p.encrypted_credentials,'')::text AS credentials,
       coalesce(p.encrypted_headers,'')::text AS headers,p.timeout,p.sse_read_timeout,p.identity_mode,
       coalesce(u.name,'Anonymous')::text AS author,coalesce(p.icon,'')::text AS icon,
       (extract(epoch FROM p.updated_at)*1000000)::bigint AS revision,
       EXISTS(SELECT 1 FROM upload_files f WHERE f.tenant_id=p.tenant_id AND f.id::text=p.icon)::boolean AS uploaded
FROM tool_mcp_providers p LEFT JOIN accounts u ON u.id=p.user_id
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.id=sqlc.arg(tool)::text::uuid;

-- name: LockMCPUpload :one
SELECT f.id::text AS id FROM upload_files f WHERE f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.id=sqlc.arg(icon)::text::uuid FOR UPDATE;

-- name: AddMCPConfiguration :one
INSERT INTO tool_mcp_providers(tenant_id,user_id,name,server_identifier,server_url,server_url_hash,icon,encrypted_headers,encrypted_credentials,
 timeout,sse_read_timeout,authed,tools,identity_mode)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(actor)::text::uuid,sqlc.arg(provider),sqlc.arg(server),
 sqlc.arg(address),sqlc.arg(url_hash),sqlc.arg(icon)::text,nullif(sqlc.arg(headers)::text,''),nullif(sqlc.arg(credentials)::text,''),
 sqlc.arg(timeout),sqlc.arg(read_timeout),sqlc.arg(authed),sqlc.arg(tools),sqlc.arg(mode))
RETURNING id::text AS id;

-- name: EditMCPConfiguration :execrows
UPDATE tool_mcp_providers SET name=sqlc.arg(provider),server_identifier=sqlc.arg(server),server_url=sqlc.arg(address),
 server_url_hash=sqlc.arg(url_hash),icon=sqlc.arg(icon)::text,encrypted_headers=nullif(sqlc.arg(headers)::text,''),
 encrypted_credentials=nullif(sqlc.arg(credentials)::text,''),timeout=sqlc.arg(timeout),sse_read_timeout=sqlc.arg(read_timeout),
 authed=sqlc.arg(authed),tools=sqlc.arg(tools),identity_mode=sqlc.arg(mode),updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond')
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(tool)::text::uuid
  AND (extract(epoch FROM updated_at)*1000000)::bigint=sqlc.arg(revision)::bigint;

-- name: RemoveMCPConfiguration :execrows
DELETE FROM tool_mcp_providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(tool)::text::uuid;

-- name: SaveMCPAuthorization :one
UPDATE tool_mcp_providers SET encrypted_credentials=nullif(sqlc.arg(credentials)::text,''),
 authed=sqlc.arg(authed),tools=sqlc.arg(tools),
 updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond')
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(tool)::text::uuid
 AND (extract(epoch FROM updated_at)*1000000)::bigint=sqlc.arg(revision)::bigint
RETURNING (extract(epoch FROM updated_at)*1000000)::bigint AS new_revision;
