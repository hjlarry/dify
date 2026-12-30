-- Lock in a stable order before dropping any owners. New bindings lock the
-- Agent for share, so the owner check in ArchiveAppAgents sees committed writes.
-- name: LockAppAgents :many
SELECT g.id::text AS agent_id,g.scope
FROM agents g
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.status='active'
 AND ((sqlc.arg(is_agent)::boolean AND g.scope='roster' AND g.source IN ('agent_app','imported') AND g.app_id=sqlc.arg(app)::text::uuid)
 OR (g.scope='workflow_only' AND (g.app_id=sqlc.arg(app)::text::uuid OR EXISTS (
  SELECT 1 FROM workflow_agent_node_bindings b WHERE b.tenant_id=g.tenant_id AND b.app_id=sqlc.arg(app)::text::uuid
   AND b.binding_type='inline_agent' AND b.agent_id=g.id))))
ORDER BY g.id FOR UPDATE;

-- name: DropAppWorkflowBindings :exec
DELETE FROM workflow_agent_node_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid;

-- A binding to any exact historical or draft version retains an inline Agent.
-- A roster Agent is archived with its own app; external bindings stay pinned.
-- name: ArchiveAppAgents :many
UPDATE agents g SET status='archived',archived_by=nullif(sqlc.arg(account)::text,'')::uuid,
 archived_at=now(),updated_by=nullif(sqlc.arg(account)::text,'')::uuid,updated_at=now()
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.status='active'
 AND g.id::text=ANY(sqlc.arg(agents)::text[])
 AND (g.scope='roster' OR NOT EXISTS (
  SELECT 1 FROM workflow_agent_node_bindings b JOIN workflows w ON w.tenant_id=b.tenant_id
   AND w.app_id=b.app_id AND w.id=b.workflow_id AND w.version=b.workflow_version
  WHERE b.tenant_id=g.tenant_id AND b.agent_id=g.id))
RETURNING g.id::text AS agent_id, g.scope, coalesce(g.backing_app_id::text,'')::text AS backing_app;

-- name: ReleaseArchivedAgentBindings :exec
WITH pending AS (
 INSERT INTO go_agent_collection(tenant_id,kind,resource_id)
 SELECT g.tenant_id,'agent',g.id FROM agents g
 WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.status='archived' AND g.id::text=ANY(sqlc.arg(agents)::text[])
 ON CONFLICT DO NOTHING
), unbind AS (
 DELETE FROM agent_skill_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id::text=ANY(sqlc.arg(agents)::text[])
), untag AS (
 DELETE FROM tag_bindings b USING tags t WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND t.tenant_id=b.tenant_id
 AND t.id=b.tag_id AND t.type='agent' AND b.target_id::text=ANY(sqlc.arg(agents)::text[])
)
UPDATE agent_home_snapshots SET status='retired',retired_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id::text=ANY(sqlc.arg(agents)::text[]) AND status='active';

-- name: LockUnownedBackingApp :one
SELECT a.id::text FROM apps a
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.mode='agent'
 AND NOT EXISTS(SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.status='active'
   AND (g.app_id=a.id OR g.backing_app_id=a.id))
FOR UPDATE;

-- Workspaces can belong to a caller through a workflow tool run, a direct
-- native context, or an arbitrarily deep child of the root Agent call.
-- name: RetireAppWorkspaces :exec
WITH owned AS (
 SELECT w.id,w.tenant_id FROM agent_workspaces w
 WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.status='active' AND (
  w.app_id=sqlc.arg(app)::text::uuid OR
  (w.owner_type='workflow_run' AND EXISTS (
    SELECT 1 FROM workflow_node_executions n JOIN agent_workspace_bindings b ON b.id=n.agent_workspace_binding_id
      AND b.tenant_id=n.tenant_id AND b.app_id=n.app_id AND b.workspace_id=w.id
    WHERE n.tenant_id=w.tenant_id AND n.app_id=w.app_id AND n.workflow_run_id=w.owner_id AND n.triggered_from='workflow-tool'
     AND coalesce(nullif(n.process_data,'')::jsonb->>'workflow_tool_root_app_id',
       (SELECT r.app_id::text FROM workflow_runs r WHERE r.tenant_id=n.tenant_id AND r.id=n.workflow_run_id))=sqlc.arg(app)::text))
  OR EXISTS (
   SELECT 1 FROM agent_call_contexts x
   WHERE x.tenant_id=w.tenant_id AND x.id=w.owner_id
    AND ((x.target_kind='dify' AND w.owner_type='conversation') OR
        (x.target_kind='temporary' AND w.owner_type='agent_call_context' AND x.app_id=w.app_id))
    AND ((x.target_kind='dify' AND x.app_id=sqlc.arg(app)::text::uuid) OR EXISTS (
     SELECT 1 FROM agent_calls c JOIN agent_call_parent_runs p ON p.tenant_id=c.tenant_id AND p.root_run_id=c.root_run_id
     WHERE c.tenant_id=x.tenant_id AND c.context_id=x.id AND p.parent_call_id IS NULL AND p.app_id=sqlc.arg(app)::text::uuid)))
 ) ORDER BY w.id FOR UPDATE
), retire AS (
 UPDATE agent_workspaces w SET status='retired',active_guard=NULL,retired_at=now(),updated_at=now()
 FROM owned o WHERE w.tenant_id=o.tenant_id AND w.id=o.id
)
UPDATE agent_workspace_bindings b SET status='retired',retired_at=now(),updated_at=now()
FROM owned o WHERE b.tenant_id=o.tenant_id AND b.workspace_id=o.id AND b.status='active';

-- A shared workspace stays live while it has an active sibling binding.
-- name: ReleaseAgentWorkspaceBindings :many
UPDATE agent_workspace_bindings SET status='retired',retired_at=now(),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id::text=ANY(sqlc.arg(agents)::text[]) AND status='active'
RETURNING workspace_id::text;

-- name: RetireEmptyAgentWorkspaces :exec
UPDATE agent_workspaces w SET status='retired',active_guard=NULL,retired_at=now(),updated_at=now()
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.id::text=ANY(sqlc.arg(workspaces)::text[]) AND w.status='active'
AND NOT EXISTS (SELECT 1 FROM agent_workspace_bindings b WHERE b.workspace_id=w.id AND b.tenant_id=w.tenant_id AND b.status='active');

-- name: LockAgentWorkspaces :exec
SELECT w.id FROM agent_workspaces w
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.status='active' AND EXISTS (
 SELECT 1 FROM agent_workspace_bindings b WHERE b.workspace_id=w.id AND b.tenant_id=w.tenant_id
 AND b.agent_id::text=ANY(sqlc.arg(agents)::text[]) AND b.status='active')
ORDER BY w.id FOR UPDATE;

-- name: LockDisplacedInlineAgents :many
SELECT id::text AS agent_id FROM agents
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND scope='workflow_only' AND status='active' AND id=ANY(sqlc.arg(agents)::text[]::uuid[])
ORDER BY id FOR UPDATE;

-- Only explicit retirement creates a purge request. A historical archive by
-- itself is not a request to delete anything. The remote cleanup worker
-- removes bindings and home rows only after the backend acknowledges them.
-- name: PurgeArchivedAgents :execrows
WITH eligible AS MATERIALIZED (
 SELECT g.tenant_id,g.id,g.difyctl_pat_id
 FROM go_agent_collection j JOIN agents g ON g.tenant_id=j.tenant_id AND g.id=j.resource_id
 WHERE j.kind='agent' AND g.status='archived'
  AND NOT EXISTS(SELECT 1 FROM agent_workspace_bindings b WHERE b.tenant_id=g.tenant_id AND b.agent_id=g.id)
  AND NOT EXISTS(SELECT 1 FROM agent_home_snapshots h WHERE h.tenant_id=g.tenant_id AND h.agent_id=g.id)
 ORDER BY g.tenant_id,g.id LIMIT 32 FOR UPDATE OF g,j SKIP LOCKED
), revoked AS (
 UPDATE personal_access_tokens p SET revoked_at=now() FROM eligible e
 WHERE p.id=e.difyctl_pat_id AND p.revoked_at IS NULL
), debug AS (
 DELETE FROM agent_debug_conversations c USING eligible e WHERE c.tenant_id=e.tenant_id AND c.agent_id=e.id
), revisions AS (
 DELETE FROM agent_config_revisions r USING eligible e WHERE r.tenant_id=e.tenant_id AND r.agent_id=e.id
), drafts AS (
 DELETE FROM agent_config_drafts d USING eligible e WHERE d.tenant_id=e.tenant_id AND d.agent_id=e.id
), snapshots AS (
 DELETE FROM agent_config_snapshots s USING eligible e WHERE s.tenant_id=e.tenant_id AND s.agent_id=e.id
), removed AS (
 DELETE FROM agents g USING eligible e WHERE g.tenant_id=e.tenant_id AND g.id=e.id AND g.status='archived'
 RETURNING g.tenant_id,g.id
)
DELETE FROM go_agent_collection j USING removed r
WHERE j.kind='agent' AND j.tenant_id=r.tenant_id AND j.resource_id=r.id;

-- name: WorkspaceCleanupApps :many
-- Remove public applications before their private backing applications.
SELECT a.id::text FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY EXISTS(SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.backing_app_id=a.id),a.id;

-- name: LockWorkspaceCleanupApp :one
SELECT a.mode,coalesce((SELECT g.id::text FROM agents g
  WHERE g.tenant_id=a.tenant_id AND g.app_id=a.id AND g.status='active'
    AND g.scope='roster' AND g.source IN ('agent_app','imported') AND a.mode='agent'
  ORDER BY g.id LIMIT 1),'')::text AS agent
FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
FOR UPDATE OF a;

-- name: LockCleanupAgents :exec
SELECT id FROM agents WHERE tenant_id=sqlc.arg(tenant)::text::uuid ORDER BY id FOR UPDATE;

-- name: OrphanedBackingApps :many
-- A previous upgrade or interrupted deletion can leave only Agent records.
-- Never infer ownership of an app still present under a different tenant.
SELECT DISTINCT g.backing_app_id::text AS app FROM agents g
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.backing_app_id IS NOT NULL
AND NOT EXISTS(SELECT 1 FROM apps a WHERE a.id=g.backing_app_id)
AND NOT EXISTS(SELECT 1 FROM go_app_deletions d WHERE d.tenant_id=g.tenant_id AND d.app_id=g.backing_app_id)
ORDER BY app;

-- name: ArchiveWorkspaceAgents :exec
UPDATE agents SET status='archived',archived_at=now(),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND status<>'archived';

-- name: RetireWorkspaceResources :exec
WITH unbind_nodes AS (
 DELETE FROM workflow_agent_node_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid
), unbind_skills AS (
 DELETE FROM agent_skill_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid
), unbind_snapshots AS (
 DELETE FROM agent_skill_binding_snapshots WHERE tenant_id=sqlc.arg(tenant)::text::uuid
), untag AS (
 DELETE FROM tag_bindings b USING tags t WHERE t.id=b.tag_id AND b.tenant_id=sqlc.arg(tenant)::text::uuid
 AND t.tenant_id=b.tenant_id AND t.type='agent'
), retire_home AS (
 UPDATE agent_home_snapshots SET status='retired',retired_at=now()
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND status='active'
), retire_spaces AS (
 UPDATE agent_workspaces SET status='retired',active_guard=NULL,retired_at=now(),updated_at=now()
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND status='active'
), retire_bindings AS (
 UPDATE agent_workspace_bindings SET status='retired',retired_at=now(),updated_at=now()
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND status='active'
)
INSERT INTO go_agent_collection(tenant_id,kind,resource_id)
SELECT tenant_id,'agent',id FROM agents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND status='archived'
ON CONFLICT DO NOTHING;
