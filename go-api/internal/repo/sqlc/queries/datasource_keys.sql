-- name: SourceKeyBindings :many
SELECT id::text AS id,category,provider,created_at,updated_at FROM data_source_api_key_auth_bindings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND disabled IS FALSE ORDER BY created_at,id;

-- name: AddSourceKeyBinding :exec
INSERT INTO data_source_api_key_auth_bindings(id,tenant_id,category,provider,credentials,disabled)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(category),sqlc.arg(provider),sqlc.arg(sealed)::text,false);

-- name: DeleteSourceKeyBinding :exec
DELETE FROM data_source_api_key_auth_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid;
