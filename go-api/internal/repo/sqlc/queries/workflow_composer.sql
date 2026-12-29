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
