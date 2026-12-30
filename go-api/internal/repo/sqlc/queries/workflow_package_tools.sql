-- name: WorkflowPackageTools :many
SELECT p.id::text AS provider_id,p.app_id::text AS app_id,w.id::text AS workflow_id,
       coalesce(a.maintainer::text,'')::text AS maintainer,
       p.name,p.label,p.icon,p.description,p.parameter_configuration,coalesce(p.privacy_policy,'')::text AS privacy,
       ARRAY(SELECT b.label_name FROM tool_label_bindings b
             WHERE b.tool_id=p.id::text AND b.tool_type='workflow' ORDER BY b.id)::text[] AS labels
FROM tool_workflow_providers p
JOIN apps a ON a.tenant_id=p.tenant_id AND a.id=p.app_id AND a.mode='workflow'
JOIN workflows w ON w.tenant_id=a.tenant_id AND w.app_id=a.id AND w.version=p.version AND w.version<>'draft'
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.id=ANY(sqlc.arg(providers)::text[]::uuid[])
ORDER BY p.id;

-- name: ExistingWorkflowTools :many
SELECT p.id::text AS id,p.name FROM tool_workflow_providers p
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid;
