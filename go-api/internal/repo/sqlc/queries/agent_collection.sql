-- Seed after retirement commits, including pending resources on upgrade.
-- name: EnqueueRetiredAgentResources :execrows
WITH retired AS (
 SELECT tenant_id,'workspace'::text AS kind,workspace_id AS resource_id
 FROM agent_workspace_bindings WHERE status='retired'
 UNION
 SELECT tenant_id,'workspace'::text AS kind,id AS resource_id
 FROM agent_workspaces WHERE status='retired'
 UNION
 SELECT tenant_id,'home'::text AS kind,id AS resource_id
 FROM agent_home_snapshots WHERE status='retired'
)
INSERT INTO go_agent_collection (tenant_id,kind,resource_id)
SELECT r.tenant_id,r.kind,r.resource_id FROM retired r
WHERE NOT EXISTS (SELECT 1 FROM go_agent_collection q WHERE q.tenant_id=r.tenant_id AND q.kind=r.kind AND q.resource_id=r.resource_id)
ORDER BY r.tenant_id,r.kind,r.resource_id LIMIT 256
ON CONFLICT DO NOTHING;

-- name: LeaseAgentResource :one
WITH next AS (
 SELECT j.tenant_id,j.kind,j.resource_id FROM go_agent_collection j WHERE j.kind IN ('workspace','home') AND j.available_at<=now()
 ORDER BY j.available_at,j.resource_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE go_agent_collection c SET lease=sqlc.arg(token)::text::uuid,available_at=now()+interval '5 minutes'
FROM next n WHERE c.tenant_id=n.tenant_id AND c.kind=n.kind AND c.resource_id=n.resource_id
RETURNING c.tenant_id::text AS tenant,c.kind,c.resource_id::text AS resource_id;

-- name: FinishAgentResource :execrows
DELETE FROM go_agent_collection WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND kind=sqlc.arg(kind)::text
 AND resource_id=sqlc.arg(resource_id)::text::uuid AND lease=sqlc.arg(token)::text::uuid;

-- name: RetiredAgentHome :one
SELECT snapshot_ref FROM agent_home_snapshots
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(resource_id)::text::uuid AND status='retired';

-- name: ForgetRetiredAgentHome :execrows
DELETE FROM agent_home_snapshots
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(resource_id)::text::uuid
 AND snapshot_ref=sqlc.arg(ref)::text AND status='retired';

-- name: AgentCollectionWorkspace :one
SELECT status, backend_workspace_ref FROM agent_workspaces
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(resource_id)::text::uuid
FOR UPDATE;

-- name: AgentCollectionBindings :many
SELECT b.id::text AS binding_id,b.backend_binding_ref,b.status
FROM agent_workspace_bindings b
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.workspace_id=sqlc.arg(resource_id)::text::uuid
ORDER BY b.created_at,b.id FOR UPDATE;

-- name: ForgetRetiredBindings :execrows
DELETE FROM agent_workspace_bindings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND workspace_id=sqlc.arg(resource_id)::text::uuid AND status='retired';

-- name: ForgetRetiredWorkspace :execrows
DELETE FROM agent_workspaces w WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.id=sqlc.arg(resource_id)::text::uuid
 AND w.status='retired' AND w.backend_workspace_ref=sqlc.arg(ref)::text
 AND NOT EXISTS(SELECT 1 FROM agent_workspace_bindings b WHERE b.tenant_id=w.tenant_id AND b.workspace_id=w.id);
