-- name: SourceCredential :one
SELECT c.id::text AS id, c.encrypted_credentials::text AS sealed, c.auth_type, c.expires_at,
       coalesce(c.user_id::text,'')::text AS owner
FROM datasource_providers c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.plugin_id=sqlc.arg(plugin) AND c.provider=sqlc.arg(provider)
  AND (sqlc.arg(selected)::text='' OR c.id=nullif(sqlc.arg(selected)::text,'')::uuid)
  AND (sqlc.arg(stored)::boolean OR c.user_id IS NULL OR c.visibility='all_team_members'
       OR c.user_id::text=sqlc.arg(actor)::text
       OR (c.visibility='partial_members' AND EXISTS (
          SELECT 1 FROM credential_permissions p WHERE p.tenant_id=c.tenant_id AND p.credential_id=c.id
          AND p.credential_type='datasource_provider' AND p.account_id::text=sqlc.arg(actor)::text AND p.has_permission)))
ORDER BY c.is_default DESC,c.created_at,c.id LIMIT 1;

-- name: BoundNotionDocuments :many
SELECT id::text AS id, coalesce(data_source_info,'')::text AS source
FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND enabled AND data_source_type='notion_import' ORDER BY id;

-- name: LockNotionDocuments :many
SELECT id::text AS id, coalesce(data_source_info,'')::text AS source
FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND enabled AND data_source_type='notion_import' ORDER BY id FOR UPDATE;
