-- name: WorkflowAgentCaller :one
SELECT b.id::text AS binding_id, a.id::text AS agent_id,b.node_job_config,
       coalesce((CASE WHEN b.binding_type='roster_agent' THEN a.active_config_snapshot_id
                      ELSE b.current_snapshot_id END)::text,'')::text AS snapshot_id,
       coalesce(x.agent_workspace_binding_id::text,'')::text AS participant_id,
       coalesce(x.process_data,'{}')::text AS process_data
FROM workflow_node_executions x
JOIN workflows w ON w.tenant_id=x.tenant_id AND w.app_id=x.app_id AND w.id=x.workflow_id
JOIN workflow_agent_node_bindings b ON b.tenant_id=w.tenant_id AND b.app_id=w.app_id AND b.workflow_id=w.id
    AND b.workflow_version=w.version AND b.node_id=x.node_id
JOIN agents a ON a.tenant_id=b.tenant_id AND a.id=b.agent_id
WHERE x.tenant_id=sqlc.arg(tenant)::text::uuid AND x.app_id=sqlc.arg(app)::text::uuid
  AND x.workflow_id=sqlc.arg(workflow)::text::uuid AND x.id=sqlc.arg(execution)::text::uuid
  AND x.node_id=sqlc.arg(node) AND x.node_type IN ('agent','agent-v2') AND x.status='running'
  AND x.workflow_run_id IS NOT DISTINCT FROM nullif(sqlc.arg(run_id)::text,'')::uuid
  AND replace(x.created_by_role,'_','-')=sqlc.arg(user_role)::text AND x.created_by=sqlc.arg(user_id)::text::uuid
  AND a.status='active' AND a.agent_kind='dify_agent'
  AND ((b.binding_type='inline_agent' AND a.scope='workflow_only' AND a.workflow_node_id=x.node_id AND a.app_id=x.app_id)
   OR (b.binding_type='roster_agent' AND a.scope='roster' AND a.active_config_snapshot_id IS NOT NULL
       AND (NOT (a.source='agent_app' OR (a.source='imported' AND a.app_id IS NOT NULL)) OR EXISTS (
        SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=a.tenant_id AND r.agent_id=a.id AND r.current_snapshot_id=a.active_config_snapshot_id
         AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))))
FOR SHARE OF b,a FOR UPDATE OF x;

-- name: AgentSessionConfig :one
SELECT c.config_snapshot,coalesce(c.home_snapshot_id::text,'')::text AS home_id,
 coalesce(a.difyctl_pat_encrypted,'')::text AS encrypted_cli
FROM agent_config_snapshots c JOIN agents a ON a.id=c.agent_id AND a.tenant_id=c.tenant_id
WHERE c.id=sqlc.arg(snapshot)::text::uuid AND a.status='active' AND a.agent_kind='dify_agent'
 AND c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.agent_id=sqlc.arg(agent)::text::uuid FOR SHARE OF c;

-- name: AgentSessionHome :one
SELECT snapshot_ref FROM agent_home_snapshots WHERE id=sqlc.arg(home)::text::uuid AND status='active'
 AND tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id=sqlc.arg(agent)::text::uuid FOR SHARE;

-- name: AgentSessionWorkspace :one
SELECT id::text AS workspace_id,backend_workspace_ref
FROM agent_workspaces
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND status='active'
 AND active_guard=1 AND owner_type=sqlc.arg(owner_kind) AND owner_id=sqlc.arg(owner_id)::text::uuid AND owner_scope_key=sqlc.arg(scope_key)
FOR UPDATE;

-- name: AgentSessionParticipants :many
SELECT id::text AS participant_id,backend_binding_ref,coalesce(session_snapshot,'')::text AS state,
 agent_config_version_id::text AS snapshot_id,agent_config_version_kind,
 coalesce(base_home_snapshot_id::text,'')::text AS home_id
FROM agent_workspace_bindings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND workspace_id=sqlc.arg(workspace)::text::uuid AND status='active' AND agent_id=sqlc.arg(agent)::text::uuid
 AND (sqlc.arg(participant)::text='' OR id=nullif(sqlc.arg(participant)::text,'')::uuid)
LIMIT 2 FOR UPDATE;

-- name: CreateAgentSessionWorkspace :execrows
INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
VALUES(sqlc.arg(workspace)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,
 sqlc.arg(owner_kind),sqlc.arg(owner_id)::text::uuid,sqlc.arg(scope_key),sqlc.arg(backend_ref))
ON CONFLICT DO NOTHING;

-- name: CreateAgentSessionBinding :execrows
INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,base_home_snapshot_id,
 agent_config_version_id,agent_config_version_kind,backend_binding_ref)
VALUES(sqlc.arg(participant)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(workspace)::text::uuid,
 sqlc.arg(agent)::text::uuid,nullif(sqlc.arg(home)::text,'')::uuid,sqlc.arg(snapshot)::text::uuid,sqlc.arg(version_kind)::text,sqlc.arg(backend_ref));

-- name: AttachAgentSession :execrows
UPDATE workflow_node_executions SET agent_workspace_binding_id=sqlc.arg(participant)::text::uuid,process_data=sqlc.arg(metadata)::text
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND workflow_id=sqlc.arg(workflow)::text::uuid
 AND id=sqlc.arg(execution)::text::uuid AND status='running' AND agent_workspace_binding_id IS NULL;

-- name: SaveAgentSession :execrows
UPDATE agent_workspace_bindings b SET session_snapshot=sqlc.arg(state)::text,updated_at=now()
FROM agent_workspaces w,workflow_node_executions x
WHERE b.id=sqlc.arg(participant)::text::uuid AND b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.app_id=sqlc.arg(app)::text::uuid
 AND b.agent_id=sqlc.arg(agent)::text::uuid AND b.agent_config_version_kind='snapshot'
 AND b.agent_config_version_id=sqlc.arg(snapshot)::text::uuid AND b.status='active'
 AND coalesce(b.session_snapshot,'')=sqlc.arg(previous)::text
 AND w.id=b.workspace_id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id AND w.status='active'
 AND w.owner_type=sqlc.arg(owner_kind) AND w.owner_id=sqlc.arg(owner_id)::text::uuid AND w.owner_scope_key=sqlc.arg(scope_key)
 AND x.tenant_id=b.tenant_id AND x.app_id=b.app_id AND x.id=sqlc.arg(execution)::text::uuid
 AND x.node_id=sqlc.arg(node) AND x.workflow_id=sqlc.arg(workflow)::text::uuid AND x.agent_workspace_binding_id=b.id;
