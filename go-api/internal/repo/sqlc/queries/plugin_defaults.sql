-- name: EnqueuePluginDefaults :exec
INSERT INTO go_plugin_defaults(tenant_id,plugin_ids)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(plugin_ids)::text[])
ON CONFLICT (tenant_id) DO NOTHING;

-- name: ClaimPluginDefaults :one
WITH next AS (
 SELECT j.tenant_id FROM go_plugin_defaults j JOIN tenants t ON t.id=j.tenant_id
 WHERE t.status='normal' AND j.failed_at IS NULL AND j.available_at<=now()
 ORDER BY j.available_at,j.tenant_id LIMIT 1 FOR UPDATE OF j SKIP LOCKED
)
UPDATE go_plugin_defaults j SET lease=sqlc.arg(lease)::text::uuid,attempt=j.attempt+1,available_at=now()+interval '5 minutes'
FROM next WHERE j.tenant_id=next.tenant_id
RETURNING j.tenant_id::text AS tenant,j.plugin_ids,j.identifiers,coalesce(j.task_id::text,'')::text AS task_id,j.attempt;

-- name: PinDefaultPackages :execrows
UPDATE go_plugin_defaults SET identifiers=sqlc.arg(identifiers)::text[]
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND lease=sqlc.arg(lease)::text::uuid
 AND available_at>clock_timestamp() AND cardinality(identifiers)=0 AND task_id IS NULL;

-- name: AwaitDefaultInstall :execrows
UPDATE go_plugin_defaults SET task_id=sqlc.arg(task)::text::uuid,lease=NULL,attempt=0,available_at=now()+interval '5 seconds'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND lease=sqlc.arg(lease)::text::uuid
 AND available_at>clock_timestamp() AND task_id IS NULL AND cardinality(identifiers)>0;

-- name: RetryPluginDefaults :execrows
UPDATE go_plugin_defaults SET lease=NULL,available_at=now()+interval '5 seconds'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp();

-- name: LockPluginDefaults :one
SELECT t.id::text AS tenant FROM go_plugin_defaults j JOIN tenants t ON t.id=j.tenant_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND t.status='normal'
 AND j.lease=sqlc.arg(lease)::text::uuid AND j.available_at>clock_timestamp()
FOR UPDATE OF j FOR SHARE OF t;

-- name: CompletePluginDefaults :execrows
DELETE FROM go_plugin_defaults WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp();

-- name: FailPluginDefaults :execrows
UPDATE go_plugin_defaults SET lease=NULL,failed_at=now(),failure=sqlc.arg(reason)::text
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp();

-- name: InitializeDefaultLLM :exec
INSERT INTO tenant_default_models(tenant_id,provider_name,model_name,model_type)
SELECT sqlc.arg(tenant)::text::uuid,sqlc.arg(provider)::text,sqlc.arg(model)::text,'llm'
WHERE NOT EXISTS(SELECT 1 FROM tenant_default_models WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND model_type IN ('llm','text-generation'))
ON CONFLICT (tenant_id,model_type) DO NOTHING;
