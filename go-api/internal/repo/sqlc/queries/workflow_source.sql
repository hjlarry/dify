-- name: PinnedWorkflowSource :one
SELECT w.graph,w.features,w.environment_variables,coalesce(w.kind,'')::text AS kind
FROM workflows w JOIN apps a ON a.id=w.app_id AND a.tenant_id=w.tenant_id
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
  AND w.id=sqlc.arg(workflow)::text::uuid AND w.version=sqlc.arg(version)::text
  AND w.version<>'draft' AND a.status='normal' AND a.mode='workflow';
