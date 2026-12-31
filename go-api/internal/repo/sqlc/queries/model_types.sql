-- name: LegacyTypeTenants :many
SELECT DISTINCT t.tenant_id::text AS tenant FROM (
 SELECT tenant_id FROM provider_models WHERE sqlc.arg(table_name)::text='provider_models' AND model_type=ANY(sqlc.arg(kinds)::text[])
 UNION ALL
 SELECT tenant_id FROM tenant_default_models WHERE sqlc.arg(table_name)::text='tenant_default_models' AND model_type=ANY(sqlc.arg(kinds)::text[])
 UNION ALL
 SELECT tenant_id FROM provider_model_settings WHERE sqlc.arg(table_name)::text='provider_model_settings' AND model_type=ANY(sqlc.arg(kinds)::text[])
 UNION ALL
 SELECT tenant_id FROM provider_model_credentials WHERE sqlc.arg(table_name)::text='provider_model_credentials' AND model_type=ANY(sqlc.arg(kinds)::text[])
) t ORDER BY tenant;

-- name: LegacyTypeGroups :many
WITH candidates AS (
 SELECT id,model_type,provider_name::text AS provider,model_name::text AS model,
 ''::text AS credential FROM provider_models
 WHERE sqlc.arg(table_name)::text='provider_models' AND tenant_id=sqlc.arg(tenant)::text::uuid AND model_type=ANY(sqlc.arg(kinds)::text[])
 UNION ALL
 SELECT id,model_type,''::text AS provider,''::text AS model,
 ''::text AS credential FROM tenant_default_models
 WHERE sqlc.arg(table_name)::text='tenant_default_models' AND tenant_id=sqlc.arg(tenant)::text::uuid AND model_type=ANY(sqlc.arg(kinds)::text[])
 UNION ALL
 SELECT id,model_type,provider_name::text AS provider,model_name::text AS model,
 ''::text AS credential FROM provider_model_settings
 WHERE sqlc.arg(table_name)::text='provider_model_settings' AND tenant_id=sqlc.arg(tenant)::text::uuid AND model_type=ANY(sqlc.arg(kinds)::text[])
 UNION ALL
 SELECT id,model_type,provider_name::text AS provider,model_name::text AS model,
 credential_name::text AS credential FROM provider_model_credentials
 WHERE sqlc.arg(table_name)::text='provider_model_credentials' AND tenant_id=sqlc.arg(tenant)::text::uuid AND model_type=ANY(sqlc.arg(kinds)::text[])
)
SELECT DISTINCT ON (provider,model,credential,model_type) id::text AS id,provider::text,model::text,credential::text,model_type::text AS kind
FROM candidates ORDER BY provider,model,credential,model_type,id;

-- name: SetModelGroupLockTimeout :exec
SELECT set_config('lock_timeout','5s',true);

-- name: LockLegacyTypeGroup :many
WITH models AS (
 SELECT r.id,r.model_type,r.updated_at,(to_jsonb(r)-'encrypted_config') AS original FROM provider_models r
 WHERE sqlc.arg(table_name)::text='provider_models' AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.model_type=ANY(sqlc.arg(kinds)::text[])
 AND r.provider_name=sqlc.arg(provider)::text AND r.model_name=sqlc.arg(model)::text
 ORDER BY r.id FOR UPDATE
),
defaults AS (
 SELECT r.id,r.model_type,r.updated_at,(to_jsonb(r)-'encrypted_config') AS original FROM tenant_default_models r
 WHERE sqlc.arg(table_name)::text='tenant_default_models' AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.model_type=ANY(sqlc.arg(kinds)::text[])
 ORDER BY r.id FOR UPDATE
),
settings AS (
 SELECT r.id,r.model_type,r.updated_at,(to_jsonb(r)-'encrypted_config') AS original FROM provider_model_settings r
 WHERE sqlc.arg(table_name)::text='provider_model_settings' AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.model_type=ANY(sqlc.arg(kinds)::text[])
 AND r.provider_name=sqlc.arg(provider)::text AND r.model_name=sqlc.arg(model)::text
 ORDER BY r.id FOR UPDATE
),
credentials AS (
 SELECT r.id,r.model_type,r.updated_at,(to_jsonb(r)-'encrypted_config') AS original FROM provider_model_credentials r
 WHERE sqlc.arg(table_name)::text='provider_model_credentials' AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.model_type=ANY(sqlc.arg(kinds)::text[])
 AND r.provider_name=sqlc.arg(provider)::text AND r.model_name=sqlc.arg(model)::text AND r.credential_name=sqlc.arg(credential)::text
 ORDER BY r.id FOR UPDATE
), combined AS (
 SELECT * FROM models
 UNION ALL
 SELECT * FROM defaults
 UNION ALL
 SELECT * FROM settings
 UNION ALL
 SELECT * FROM credentials
)
SELECT id::text AS id,model_type::text AS kind,updated_at,original::jsonb AS original FROM combined ORDER BY id;

-- name: LockLegacyCredentialLinks :many
SELECT id::text AS id,credential_id::text AS credential FROM provider_models
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND credential_id=ANY(sqlc.arg(losers)::text[]::uuid[])
ORDER BY id FOR UPDATE;

-- name: RelinkLegacyCredentials :execrows
UPDATE provider_models SET credential_id=sqlc.arg(winner)::text::uuid,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(model_ids)::text[]::uuid[])
AND credential_id=ANY(sqlc.arg(losers)::text[]::uuid[]);

-- name: RemoveDuplicateProviderModels :execrows
DELETE FROM provider_models WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(losers)::text[]::uuid[]);

-- name: CanonicalizeProviderModels :execrows
UPDATE provider_models SET model_type=sqlc.arg(canonical)::text,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND model_type=sqlc.arg(legacy)::text;

-- name: RemoveDuplicateDefaultModels :execrows
DELETE FROM tenant_default_models WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(losers)::text[]::uuid[]);

-- name: CanonicalizeDefaultModels :execrows
UPDATE tenant_default_models SET model_type=sqlc.arg(canonical)::text,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND model_type=sqlc.arg(legacy)::text;

-- name: RemoveDuplicateModelSettings :execrows
DELETE FROM provider_model_settings WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(losers)::text[]::uuid[]);

-- name: CanonicalizeModelSettings :execrows
UPDATE provider_model_settings SET model_type=sqlc.arg(canonical)::text,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND model_type=sqlc.arg(legacy)::text;

-- name: RemoveDuplicateModelCredentials :execrows
DELETE FROM provider_model_credentials WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(losers)::text[]::uuid[]);

-- name: CanonicalizeModelCredentials :execrows
UPDATE provider_model_credentials SET model_type=sqlc.arg(canonical)::text,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND model_type=sqlc.arg(legacy)::text;
