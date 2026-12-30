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
