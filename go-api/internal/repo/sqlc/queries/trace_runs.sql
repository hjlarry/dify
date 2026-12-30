-- Resolve a message or node through its owning app, never through the
-- tracking table alone. A direct trace takes precedence over a parent run.
-- name: TraceRunStatus :one
WITH src AS (
 SELECT a.id AS app_id,a.tenant_id,sqlc.arg(kind)::text AS kind,sqlc.arg(source)::text::uuid AS source_id,
        coalesce(m.workflow_run_id,n.workflow_run_id) AS parent_id,n.workflow_id AS node_workflow
 FROM apps a
 LEFT JOIN messages m ON sqlc.arg(kind)::text='message' AND m.app_id=a.id AND m.id=sqlc.arg(source)::text::uuid
 LEFT JOIN workflow_runs w ON sqlc.arg(kind)::text='workflow' AND w.app_id=a.id AND w.tenant_id=a.tenant_id AND w.id=sqlc.arg(source)::text::uuid
 LEFT JOIN workflow_node_executions n ON sqlc.arg(kind)::text='node' AND n.tenant_id=a.tenant_id AND n.app_id=a.id AND n.id=sqlc.arg(source)::text::uuid
 WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
 AND (m.id IS NOT NULL OR w.id IS NOT NULL OR n.id IS NOT NULL)
 AND NOT EXISTS (SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.backing_app_id=a.id AND g.scope='workflow_only')
)
SELECT coalesce(r.id::text,'')::text AS run_id,coalesce(r.state,'not_collected')::text AS state,
 coalesce(r.source_kind,'')::text AS owner_kind, coalesce(r.provider,'')::text AS provider,
 coalesce(r.provider_config::text,'')::text AS provider_config,coalesce(r.config_revision,'')::text AS config_revision,
 coalesce(nullif(r.provider_trace_id,''),r.trace_id,'')::text AS trace_id,r.trace_url,
 coalesce(r.capture_content,false)::boolean AS capture_content,coalesce(r.capture_agent,false)::boolean AS capture_agent,
 coalesce(r.span_count,0)::integer AS span_count,coalesce(r.attempts,0)::integer AS attempts,
 r.error_code,r.accepted_at,coalesce(i.span_id,'')::text AS span_id,coalesce(r.span_urls->>i.span_id,'')::text AS span_url
FROM src s
LEFT JOIN LATERAL (
 SELECT t.* FROM application_trace_runs t
 WHERE t.tenant_id=s.tenant_id AND t.app_id=s.app_id
  AND ((t.source_kind=s.kind AND t.source_id=s.source_id) OR (t.source_kind='workflow' AND t.source_id=s.parent_id))
 ORDER BY (t.source_kind=s.kind) DESC LIMIT 1
) r ON true
LEFT JOIN LATERAL (
 SELECT v.span_id FROM application_trace_invocations v
 WHERE v.run_id=r.id AND v.node_execution_id=CASE
   WHEN s.kind='node' AND r.source_kind='workflow' THEN s.source_id ELSE nullif(sqlc.arg(node_id)::text,'')::uuid END
 ORDER BY v.attempt DESC,v.created_at DESC,v.id DESC LIMIT 1
) i ON true
WHERE s.kind<>'node' OR s.parent_id IS NULL OR r.source_kind='node' OR EXISTS(
 SELECT 1 FROM workflow_runs p WHERE p.id=s.parent_id AND p.app_id=s.app_id AND p.tenant_id=s.tenant_id AND p.workflow_id=s.node_workflow
);
