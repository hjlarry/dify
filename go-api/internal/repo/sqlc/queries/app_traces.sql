-- name: TraceDestinations :many
SELECT a.tracing::text AS policy,c.tracing_provider::text AS provider,
 c.tracing_config::json AS config,c.updated_at
FROM apps a JOIN trace_app_config c ON c.app_id=a.id JOIN tenants t ON t.id=a.tenant_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND a.status='normal' AND t.status<>'archive' AND c.is_active
 AND a.tracing IS NOT NULL AND c.tracing_provider IN ('langsmith','langfuse') AND c.tracing_config IS NOT NULL;

-- name: ConsoleTracePolicy :one
SELECT coalesce(a.tracing,'')::text AS policy
FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
 AND NOT EXISTS (SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.backing_app_id=a.id AND g.scope='workflow_only');

-- name: ConsoleTraceConfig :one
SELECT coalesce(c.id::text,'')::text AS id,coalesce(c.tracing_config::text,'')::text AS config,
       coalesce(c.is_active,false)::boolean AS active,c.created_at,c.updated_at
FROM apps a LEFT JOIN trace_app_config c ON c.app_id=a.id AND c.tracing_provider=sqlc.arg(provider)::text
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
 AND NOT EXISTS (SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.backing_app_id=a.id AND g.scope='workflow_only');

-- name: LockTraceRevision :one
SELECT c.id::text FROM trace_app_config c JOIN apps a ON c.app_id=a.id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND c.id=sqlc.arg(id)::text::uuid AND c.tracing_provider=sqlc.arg(provider)::text AND c.is_active=sqlc.arg(active)::boolean
 AND c.tracing_config::jsonb IS NOT DISTINCT FROM NULLIF(sqlc.arg(config)::text,'')::jsonb
FOR UPDATE OF c;

-- name: InsertTraceConfig :execrows
INSERT INTO trace_app_config(app_id,tracing_provider,tracing_config)
SELECT a.id,sqlc.arg(provider)::text,sqlc.arg(config)::text::json FROM apps a
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
ON CONFLICT(app_id,tracing_provider) DO NOTHING;

-- name: UpdateTraceConfig :execrows
UPDATE trace_app_config c SET tracing_config=sqlc.arg(config)::text::json,
 is_active=c.is_active OR sqlc.arg(activate)::boolean,updated_at=now()
FROM apps a WHERE c.app_id=a.id AND a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND c.id=sqlc.arg(id)::text::uuid AND c.tracing_provider=sqlc.arg(provider)::text;

-- name: DeleteTraceConfig :execrows
DELETE FROM trace_app_config c USING apps a WHERE c.app_id=a.id AND a.id=sqlc.arg(app)::text::uuid
 AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.tracing_provider=sqlc.arg(provider)::text;

-- name: SetTracePolicy :execrows
UPDATE apps SET tracing=sqlc.arg(policy)::text,updated_at=now()
WHERE id=sqlc.arg(app)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND status='normal';
