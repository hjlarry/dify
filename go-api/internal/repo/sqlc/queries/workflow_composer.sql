-- name: ComposerWorkflowApp :one
SELECT id::text FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(app)::text::uuid
 AND mode IN ('workflow','advanced-chat') AND status='normal';

-- Both explicitly frozen nodes and floating roster references are affected.
-- name: ComposerSnapshotImpact :many
SELECT b.app_id::text AS app,b.workflow_id::text AS workflow,b.node_id
FROM workflow_agent_node_bindings b
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid
 AND (b.current_snapshot_id=sqlc.arg(snapshot)::text::uuid OR
 (b.binding_type='roster_agent' AND b.agent_id=(SELECT s.agent_id FROM agent_config_snapshots s
 WHERE s.tenant_id=b.tenant_id AND s.id=sqlc.arg(snapshot)::text::uuid)))
ORDER BY b.app_id,b.workflow_id,b.node_id;

-- name: LockComposerBinding :one
SELECT b.id::text AS id,b.binding_type,coalesce(b.agent_id::text,'')::text AS agent,
 coalesce(b.current_snapshot_id::text,'')::text AS snapshot,b.node_job_config
FROM workflow_agent_node_bindings b WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid
 AND b.app_id=sqlc.arg(app)::text::uuid AND b.workflow_id=sqlc.arg(workflow)::text::uuid
 AND b.node_id=sqlc.arg(node) AND b.workflow_version='draft'
FOR UPDATE;

-- name: ReadComposerRevision :one
SELECT coalesce(r.revision::text,'0')::text AS revision,coalesce(r.managed,false)::boolean AS managed
FROM (SELECT 1 AS item) seed LEFT JOIN composer_draft_revisions r
 ON r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.scope=sqlc.arg(scope);

-- name: NodeEditorVersion :one
SELECT v.config_snapshot,coalesce(v.home_snapshot_id::text,'')::text AS home,
 json_build_object('id',v.id,'version',v.version,'display_version',NULL,'snapshot_version',NULL,
 'summary',NULL,'version_note',v.version_note,'created_by',v.created_by,
 'created_at',floor(extract(epoch FROM v.created_at))::bigint)::text AS metadata
FROM agent_config_snapshots v
WHERE v.tenant_id=sqlc.arg(tenant)::text::uuid AND v.agent_id=sqlc.arg(agent)::text::uuid
 AND v.id=sqlc.arg(snapshot)::text::uuid;

-- name: AttachAgentRuntimeApp :execrows
UPDATE agents SET backing_app_id=sqlc.arg(app)::text::uuid,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(agent)::text::uuid
 AND status='active' AND scope='workflow_only' AND backing_app_id IS NULL;

-- name: CreateWorkflowAgent :one
INSERT INTO agents(tenant_id,app_id,workflow_id,workflow_node_id,name,description,role,
 icon_type,icon,icon_background,agent_kind,scope,source,status,created_by,updated_by)
SELECT w.tenant_id,w.app_id,w.id,sqlc.arg(node),sqlc.arg(name),sqlc.arg(description),sqlc.arg(role),
 sqlc.narg(icon_type)::text,sqlc.narg(icon)::text,sqlc.narg(background)::text,
 'dify_agent','workflow_only',CASE WHEN sqlc.arg(imported)::boolean THEN 'imported' ELSE 'workflow' END,'active',sqlc.arg(actor)::text::uuid,sqlc.arg(actor)::text::uuid
FROM workflows w WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND w.id=sqlc.arg(workflow)::text::uuid AND w.version='draft'
RETURNING id::text;

-- name: WorkflowCallOwners :many
-- Keep the owners stable through publication, including an Agent referenced
-- by several nodes. Use the same ordering across different workflows.
SELECT g.id::text AS id,g.status,g.name,coalesce(g.updated_by::text,g.created_by::text,'')::text AS maintainer
FROM agents g
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND g.agent_kind='dify_agent'
ORDER BY g.id FOR SHARE;

-- name: WorkflowAgentConfigurations :many
-- Plan external tool checks before acquiring the publication locks. The
-- transaction must find checks for every selected tool-bearing snapshot.
SELECT DISTINCT ON (v.id) v.id::text AS version_id,v.config_snapshot
FROM workflows w JOIN workflow_agent_node_bindings b ON b.tenant_id=w.tenant_id
 AND b.app_id=w.app_id AND b.workflow_id=w.id AND b.workflow_version=w.version
JOIN agents g ON g.tenant_id=b.tenant_id AND g.id=b.agent_id
JOIN agent_config_snapshots v ON v.tenant_id=g.tenant_id AND v.agent_id=g.id
 AND v.id=CASE WHEN b.binding_type='roster_agent' THEN g.active_config_snapshot_id ELSE b.current_snapshot_id END
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND w.version='draft' AND g.status='active' AND g.agent_kind='dify_agent'
 AND ((b.binding_type='roster_agent' AND g.scope='roster')
 OR (b.binding_type='inline_agent' AND g.scope='workflow_only' AND g.app_id=w.app_id AND g.workflow_id=w.id AND g.workflow_node_id=b.node_id))
ORDER BY v.id;
