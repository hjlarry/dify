-- name: TraceDestinations :many
SELECT a.tracing::text AS policy,c.tracing_provider::text AS provider,
 c.tracing_config::json AS config,c.updated_at
FROM apps a JOIN trace_app_config c ON c.app_id=a.id JOIN tenants t ON t.id=a.tenant_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND a.status='normal' AND t.status<>'archive' AND c.is_active
 AND a.tracing IS NOT NULL AND c.tracing_provider IN ('langsmith','langfuse') AND c.tracing_config IS NOT NULL;
