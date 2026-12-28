-- name: NotionBindings :many
SELECT id::text AS id, source_info, created_at FROM data_source_oauth_bindings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND provider='notion' AND disabled IS NOT TRUE
ORDER BY created_at,id;

-- name: ReadNotionBinding :one
SELECT access_token,source_info FROM data_source_oauth_bindings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND provider='notion' AND disabled IS NOT TRUE;

-- name: BindNotionAccount :exec
WITH existing AS (
 UPDATE data_source_oauth_bindings SET source_info=sqlc.arg(info)::jsonb,disabled=false,updated_at=now()
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND provider='notion' AND access_token=sqlc.arg(token)
 RETURNING id
)
INSERT INTO data_source_oauth_bindings(id,tenant_id,provider,access_token,source_info,disabled)
 SELECT sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,'notion',sqlc.arg(token),sqlc.arg(info)::jsonb,false
 WHERE NOT EXISTS(SELECT 1 FROM existing);

-- name: UpdateNotionBinding :execrows
UPDATE data_source_oauth_bindings SET source_info=sqlc.arg(info)::jsonb,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND provider='notion'
AND disabled IS NOT TRUE AND access_token=sqlc.arg(token) AND source_info=sqlc.arg(previous)::jsonb;

-- name: ToggleNotionBinding :one
UPDATE data_source_oauth_bindings SET disabled=sqlc.arg(disable)::boolean, updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND provider='notion'
AND coalesce(disabled,false)<>sqlc.arg(disable)::boolean RETURNING id::text;

-- name: NotionBindingExists :one
SELECT EXISTS(SELECT 1 FROM data_source_oauth_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND provider='notion');
