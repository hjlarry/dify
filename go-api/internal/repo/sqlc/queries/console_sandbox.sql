-- name: ConsoleAgentSandbox :one
SELECT b.agent_id::text AS agent_id,b.agent_config_version_id::text AS version_id,
       b.agent_config_version_kind::text AS version_kind,b.backend_binding_ref::text AS binding_ref
FROM agent_workspace_bindings b
JOIN agent_workspaces w ON w.id=b.workspace_id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id
 AND w.owner_type=sqlc.arg(caller_type)::text AND w.owner_id=sqlc.arg(caller_id)::text::uuid
 AND w.owner_scope_key='root' AND w.status='active'
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.app_id=sqlc.arg(app)::text::uuid
 AND b.agent_id=sqlc.arg(agent)::text::uuid AND b.status='active'
 AND ((w.owner_type='conversation' AND EXISTS (
   SELECT 1 FROM conversations c WHERE c.id=w.owner_id AND c.app_id=b.app_id AND NOT c.is_deleted
    AND c.from_account_id=sqlc.arg(account)::text::uuid AND c.agent_workspace_binding_id=b.id
 )) OR (w.owner_type='build_draft' AND EXISTS (
   SELECT 1 FROM agent_config_drafts d WHERE d.id=w.owner_id AND d.tenant_id=b.tenant_id AND d.agent_id=b.agent_id
    AND d.account_id=sqlc.arg(account)::text::uuid AND d.draft_type='debug_build' AND d.agent_workspace_binding_id=b.id
 )));

-- name: ConsoleWorkflowSandbox :one
SELECT b.agent_id::text AS agent_id,b.agent_config_version_id::text AS version_id,
       b.agent_config_version_kind::text AS version_kind,b.backend_binding_ref::text AS binding_ref,
       w.owner_type::text AS owner_type,w.owner_id::text AS owner_id,w.owner_scope_key::text AS scope_key,
       coalesce(x.process_data,'{}')::text AS process_data,
       coalesce((SELECT m.conversation_id::text FROM messages m WHERE m.app_id=x.app_id
        AND m.workflow_run_id=x.workflow_run_id LIMIT 1),'')::text AS conversation_id
FROM workflow_node_executions x
JOIN agent_workspace_bindings b ON b.id=x.agent_workspace_binding_id AND b.tenant_id=x.tenant_id
 AND b.app_id=x.app_id AND b.status='active'
JOIN agent_workspaces w ON w.id=b.workspace_id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id AND w.status='active'
WHERE x.tenant_id=sqlc.arg(tenant)::text::uuid AND x.app_id=sqlc.arg(app)::text::uuid
 AND x.workflow_run_id=sqlc.arg(run_id)::text::uuid AND x.node_id=sqlc.arg(node)::text
 AND x.id=sqlc.arg(execution)::text::uuid AND x.node_type IN ('agent','agent-v2');
