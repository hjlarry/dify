-- name: CustomAPITool :one
SELECT p.id::text AS id,p.name,p.description,p.icon,p.schema,p.schema_type_str,p.tools_str,p.credentials_str,p.privacy_policy,p.custom_disclaimer,
       coalesce(u.name,'Anonymous')::text AS author,
       ARRAY(SELECT b.label_name FROM tool_label_bindings b
             WHERE b.tool_type='api' AND b.tool_id=p.id::text ORDER BY b.label_name)::text[] AS labels
FROM tool_api_providers p LEFT JOIN accounts u ON u.id=p.user_id
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.name=sqlc.arg(provider);

-- name: CreateCustomAPITool :one
INSERT INTO tool_api_providers(tenant_id,user_id,name,icon,schema,schema_type_str,description,tools_str,credentials_str,privacy_policy,custom_disclaimer)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(actor)::text::uuid,sqlc.arg(provider),sqlc.arg(icon),sqlc.arg(document),
 sqlc.arg(kind),sqlc.arg(description),sqlc.arg(operations),sqlc.arg(sealed),sqlc.narg(privacy),sqlc.arg(disclaimer))
RETURNING id::text AS id;

-- name: UpdateCustomAPITool :execrows
UPDATE tool_api_providers SET name=sqlc.arg(provider),icon=sqlc.arg(icon),schema=sqlc.arg(document),
 schema_type_str=sqlc.arg(kind),description=sqlc.arg(description),tools_str=sqlc.arg(operations),
 credentials_str=sqlc.arg(sealed),privacy_policy=sqlc.narg(privacy),custom_disclaimer=sqlc.arg(disclaimer),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(tool)::text::uuid
 AND name=sqlc.arg(original) AND credentials_str=sqlc.arg(previous);

-- name: RemoveCustomAPITool :one
DELETE FROM tool_api_providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND name=sqlc.arg(provider)
RETURNING id::text AS id;
