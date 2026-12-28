-- name: LockProviderConfiguration :exec
SELECT pg_advisory_xact_lock(hashtextextended('model-config:' || sqlc.arg(tenant)::text,0));

-- name: ListProviderCredentials :many
SELECT c.id::text AS id,c.provider_name,''::text AS model_name,''::text AS model_type,
       c.credential_name,c.encrypted_config,c.created_at
FROM provider_credentials c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
AND (c.visibility='all_team_members' OR c.user_id::text=sqlc.arg(actor)::text
 OR (c.visibility='partial_members' AND EXISTS (
  SELECT 1 FROM credential_permissions p WHERE p.tenant_id=c.tenant_id AND p.credential_id=c.id
    AND p.credential_type='provider_credential' AND p.account_id::text=sqlc.arg(actor)::text AND p.has_permission)))
UNION ALL
SELECT m.id::text,m.provider_name,m.model_name,m.model_type,m.credential_name,m.encrypted_config,m.created_at
FROM provider_model_credentials m WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY created_at,id;

-- name: ListProviderBindings :many
SELECT p.id::text AS id,p.provider_name,p.provider_type,''::text AS model_name,''::text AS model_type,
       coalesce(p.credential_id::text,'')::text AS credential_id,p.is_valid,
       CASE WHEN p.credential_id IS NULL THEN coalesce(p.encrypted_config,'') ELSE '' END::text AS legacy_config,
       coalesce(p.quota_type,'')::text AS quota_type,p.quota_limit,p.quota_used
FROM providers p WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid
UNION ALL
SELECT m.id::text,m.provider_name,'custom'::text,m.model_name,m.model_type,coalesce(m.credential_id::text,''),m.is_valid,
       CASE WHEN m.credential_id IS NULL THEN coalesce(m.encrypted_config,'') ELSE '' END::text,
       ''::text,NULL::bigint,NULL::bigint
FROM provider_models m WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY provider_name,model_type,model_name,id;

-- name: ProviderPreferences :many
SELECT provider_name,preferred_provider_type FROM tenant_preferred_model_providers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid ORDER BY updated_at,id;

-- name: ProviderModelSettings :many
SELECT provider_name,model_name,model_type,enabled FROM provider_model_settings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid ORDER BY updated_at,id;

-- name: WorkspaceDefaultModels :many
SELECT provider_name,model_name,model_type FROM tenant_default_models
WHERE tenant_id=sqlc.arg(tenant)::text::uuid ORDER BY updated_at,id;

-- name: AddProviderCredential :one
INSERT INTO provider_credentials(tenant_id,provider_name,credential_name,encrypted_config)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(provider),sqlc.arg(name),sqlc.arg(config))
RETURNING id::text AS id;

-- name: AddModelCredential :one
INSERT INTO provider_model_credentials(tenant_id,provider_name,model_name,model_type,credential_name,encrypted_config)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(provider),sqlc.arg(model),sqlc.arg(model_type),sqlc.arg(name),sqlc.arg(config))
RETURNING id::text AS id;

-- name: UpdateProviderCredential :execrows
UPDATE provider_credentials SET credential_name=sqlc.arg(name),encrypted_config=sqlc.arg(config),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND encrypted_config=sqlc.arg(previous);

-- name: UpdateModelCredential :execrows
UPDATE provider_model_credentials SET credential_name=sqlc.arg(name),encrypted_config=sqlc.arg(config),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND encrypted_config=sqlc.arg(previous);

-- name: DropProviderCredential :execrows
DELETE FROM provider_credentials WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid;

-- name: DropModelCredential :execrows
DELETE FROM provider_model_credentials WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid;

-- name: DropProviderGrants :exec
DELETE FROM credential_permissions
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND credential_id=sqlc.arg(id)::text::uuid AND credential_type='provider_credential';

-- name: AddProviderBinding :exec
INSERT INTO providers(tenant_id,provider_name,provider_type,is_valid,credential_id)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(provider),'custom',true,sqlc.arg(credential)::text::uuid);

-- name: AddModelBinding :exec
INSERT INTO provider_models(tenant_id,provider_name,model_name,model_type,is_valid,credential_id)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(provider),sqlc.arg(model),sqlc.arg(model_type),true,sqlc.arg(credential)::text::uuid);

-- name: ChangeProviderBinding :execrows
UPDATE providers SET is_valid=true,credential_id=nullif(sqlc.arg(credential)::text,'')::uuid,encrypted_config=NULL,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND provider_type='custom';

-- name: ChangeModelBinding :execrows
UPDATE provider_models SET is_valid=true,credential_id=nullif(sqlc.arg(credential)::text,'')::uuid,encrypted_config=NULL,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid;

-- name: DropProviderBinding :exec
DELETE FROM providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid AND provider_type='custom';

-- name: DropModelBinding :exec
DELETE FROM provider_models WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid;

-- name: ChangeProviderPreference :execrows
UPDATE tenant_preferred_model_providers SET preferred_provider_type=sqlc.arg(preference),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND provider_name=ANY(sqlc.arg(names)::text[]);

-- name: AddProviderPreference :exec
INSERT INTO tenant_preferred_model_providers(id,tenant_id,provider_name,preferred_provider_type)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(provider),sqlc.arg(preference));

-- name: ChangeModelEnabled :execrows
UPDATE provider_model_settings SET enabled=sqlc.arg(enabled),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND provider_name=ANY(sqlc.arg(names)::text[])
  AND model_name=sqlc.arg(model) AND model_type=ANY(sqlc.arg(types)::text[]);

-- name: AddModelSetting :exec
INSERT INTO provider_model_settings(tenant_id,provider_name,model_name,model_type,enabled)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(provider),sqlc.arg(model),sqlc.arg(model_type),sqlc.arg(enabled));

-- name: DropOtherDefaultModels :exec
DELETE FROM tenant_default_models WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND NOT (model_type=ANY(sqlc.arg(types)::text[]));

-- name: SetWorkspaceDefaultModel :exec
INSERT INTO tenant_default_models(tenant_id,provider_name,model_name,model_type)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(provider),sqlc.arg(model),sqlc.arg(model_type))
ON CONFLICT (tenant_id,model_type) DO UPDATE SET provider_name=excluded.provider_name,model_name=excluded.model_name,updated_at=now();

-- name: HasProviderCredentials :one
SELECT EXISTS(SELECT 1 FROM provider_credentials WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND provider_name=ANY(sqlc.arg(names)::text[]))::boolean AS present;

-- name: LockFreeProvider :one
SELECT p.quota_limit::bigint AS capacity,p.quota_used::bigint AS used
FROM providers p WHERE p.id=sqlc.arg(provider_id)::text::uuid AND p.tenant_id=sqlc.arg(tenant)::text::uuid
 AND p.provider_type='system' AND p.quota_type='free' AND p.is_valid AND p.quota_limit>=-1 AND p.quota_used>=0
FOR UPDATE;

-- name: RecordFreeDebit :execrows
INSERT INTO go_model_debits(tenant_id,request_id,provider_id,tokens,charged)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(request_id)::text::uuid,sqlc.arg(provider_id)::text::uuid,sqlc.arg(tokens),sqlc.arg(charged))
ON CONFLICT DO NOTHING;

-- name: FreeDebit :one
SELECT provider_id::text AS provider_id,tokens,charged FROM go_model_debits
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND request_id=sqlc.arg(request_id)::text::uuid;

-- name: ApplyFreeDebit :execrows
UPDATE providers SET quota_used=quota_used+sqlc.arg(amount)::bigint,last_used=now()
WHERE id=sqlc.arg(provider_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND provider_type='system' AND quota_type='free' AND is_valid AND quota_used+sqlc.arg(amount)::bigint<=quota_limit;
