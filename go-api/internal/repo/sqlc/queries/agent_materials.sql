-- name: AgentCallMaterials :many
-- A transfer cannot select a blob key. A ToolFile requires the producer's
-- native run or an accepted delivery in this exact parent, even within a tenant.
SELECT u.id::text AS id,u.name::text AS name,u.size::bigint AS size,u.extension::text AS extension,
    coalesce(u.mime_type,'')::text AS media,'local_file'::text AS method
FROM upload_files u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid
 AND u.id=ANY(sqlc.arg(uploads)::text[]::uuid[])
UNION ALL
SELECT t.id::text,t.name::text,t.size::bigint,''::text,t.mimetype::text,'tool_file'::text
FROM tool_files t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid
 AND t.id=ANY(sqlc.arg(tools)::text[]::uuid[])
 AND (t.agent_run_id=nullif(sqlc.arg(native)::text,'')::uuid OR EXISTS(
   SELECT 1 FROM agent_call_files f JOIN agent_calls c ON c.id=f.call_id AND c.tenant_id=f.tenant_id
    WHERE f.tenant_id=t.tenant_id AND f.file_id=t.id
    AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid));

-- name: OriginalCallPlan :one
-- App continuations may use another turn of the same conversation. A
-- workflow continuation must belong to the same run and node execution.
SELECT prior.* FROM agent_call_parent_runs prior
JOIN agent_call_parent_runs p ON p.id=sqlc.arg(launch)::text::uuid
 AND p.tenant_id=prior.tenant_id AND p.app_id=prior.app_id AND p.parent_agent_id=prior.parent_agent_id
 AND p.principal_kind=prior.principal_kind AND p.principal_id=prior.principal_id AND p.surface=prior.surface
 AND p.conversation_id IS NOT DISTINCT FROM prior.conversation_id
 AND p.workflow_run_id IS NOT DISTINCT FROM prior.workflow_run_id
 AND p.parent_node_execution_id IS NOT DISTINCT FROM prior.parent_node_execution_id
WHERE prior.id=sqlc.arg(pin)::text::uuid AND p.tenant_id=sqlc.arg(tenant)::text::uuid
 AND p.root_run_id=sqlc.arg(root)::text::uuid AND p.principal_id=sqlc.arg(actor)::text::uuid
 AND p.principal_kind=sqlc.arg(actor_role)::text AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.parent_agent_id=sqlc.arg(agent)::text::uuid
 AND (prior.parent_call_id IS NULL OR EXISTS(
     SELECT 1 FROM agent_calls c JOIN agent_call_parent_runs a ON a.id=c.parent_run_id AND a.tenant_id=c.tenant_id
     WHERE c.id=prior.parent_call_id AND c.target_kind='dify' AND c.target_id=prior.parent_agent_id
      AND c.tenant_id=prior.tenant_id AND c.root_run_id=prior.root_run_id
      AND c.context_id=prior.conversation_id AND c.snapshot_id=prior.config->>'configuration_id'
      AND a.principal_id=prior.principal_id AND a.principal_kind=prior.principal_kind));
