-- name: WorkflowAgentBindings :many
SELECT b.node_id,b.binding_type,coalesce(b.agent_id::text,'')::text AS agent_id,
       coalesce(b.current_snapshot_id::text,'')::text AS snapshot_id,b.node_job_config,b.id::text AS binding_id,
       coalesce(b.binding_epoch,'')::text AS binding_epoch,b.external_job_config,b.original_reference
FROM workflow_agent_node_bindings b
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.app_id=sqlc.arg(app)::text::uuid
  AND b.workflow_id=sqlc.arg(workflow)::text::uuid AND b.workflow_version=sqlc.arg(version)
ORDER BY b.node_id FOR UPDATE;

-- name: ResolveGraphAgent :one
SELECT c.id::text AS snapshot_id,c.config_snapshot
FROM agents a JOIN agent_config_snapshots c ON c.tenant_id=a.tenant_id AND c.agent_id=a.id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(agent)::text::uuid
 AND a.status='active' AND a.agent_kind='dify_agent'
 AND (
   (sqlc.arg(kind)::text='roster_agent' AND a.scope='roster' AND c.id=a.active_config_snapshot_id
    AND (NOT (a.source='agent_app' OR (a.source='imported' AND a.app_id IS NOT NULL)) OR EXISTS (
        SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=a.tenant_id AND r.agent_id=a.id AND r.current_snapshot_id=c.id
         AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version'))))
   OR (sqlc.arg(kind)::text='inline_agent' AND a.scope='workflow_only'
    AND a.app_id=sqlc.arg(app)::text::uuid AND a.workflow_id=sqlc.arg(draft)::text::uuid AND a.workflow_node_id=sqlc.arg(node)
    AND c.id=nullif(sqlc.arg(snapshot)::text,'')::uuid))
FOR SHARE OF a,c;

-- name: PutDraftBinding :execrows
INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,workflow_version,node_id,binding_type,
     agent_id,current_snapshot_id,node_job_config,created_by,updated_by)
SELECT w.tenant_id,w.app_id,w.id,w.version,sqlc.arg(node),sqlc.arg(kind),
       sqlc.arg(agent)::text::uuid,nullif(sqlc.arg(snapshot)::text,'')::uuid,sqlc.arg(job),sqlc.arg(account)::text::uuid,sqlc.arg(account)::text::uuid
FROM workflows w WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND w.id=sqlc.arg(workflow)::text::uuid AND w.version='draft'
ON CONFLICT (tenant_id,workflow_id,workflow_version,node_id) DO UPDATE SET
 binding_type=excluded.binding_type,agent_id=excluded.agent_id,current_snapshot_id=excluded.current_snapshot_id,
 node_job_config=excluded.node_job_config,updated_by=excluded.updated_by,updated_at=now(),binding_epoch=NULL,
 original_reference=NULL,external_job_config='{}'::jsonb
WHERE workflow_agent_node_bindings.app_id=excluded.app_id;

-- name: PruneDraftBindings :exec
DELETE FROM workflow_agent_node_bindings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND workflow_id=sqlc.arg(workflow)::text::uuid AND workflow_version='draft'
 AND NOT (node_id=ANY(sqlc.arg(nodes)::text[]));

-- name: SetDraftAgentGraph :execrows
UPDATE workflows SET graph=sqlc.arg(graph) WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND id=sqlc.arg(workflow)::text::uuid AND version='draft';

-- name: CopyWorkflowBinding :execrows
INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,workflow_version,node_id,binding_type,
    agent_id,current_snapshot_id,node_job_config,created_by,updated_by,binding_epoch,original_reference,external_job_config)
SELECT b.tenant_id,b.app_id,d.id,d.version,b.node_id,b.binding_type,b.agent_id,nullif(sqlc.arg(snapshot)::text,'')::uuid,
       b.node_job_config,b.created_by,b.updated_by,b.binding_epoch,b.original_reference,b.external_job_config
FROM workflow_agent_node_bindings b JOIN workflows d ON d.app_id=b.app_id AND d.tenant_id=b.tenant_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.app_id=sqlc.arg(app)::text::uuid
AND b.id=sqlc.arg(binding)::text::uuid AND b.workflow_id=sqlc.arg(source_workflow)::text::uuid AND b.workflow_version=sqlc.arg(source_version)
AND d.id=sqlc.arg(destination)::text::uuid;

-- name: ExternalWorkflowAgent :one
SELECT g.name,h.enabled FROM agents g JOIN external_agent_heads h ON h.tenant_id=g.tenant_id AND h.agent_id=g.id
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid
  AND g.agent_kind='external_a2a' AND g.scope='roster' AND g.status='active' AND h.deleted_at IS NULL
  AND h.active_connection_revision_id IS NOT NULL FOR SHARE OF g,h;

-- name: PutExternalDraftBinding :execrows
INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,workflow_version,node_id,binding_type,agent_id,
 node_job_config,binding_epoch,external_job_config,original_reference,created_by,updated_by)
SELECT w.tenant_id,w.app_id,w.id,w.version,sqlc.arg(node),'roster_agent',nullif(sqlc.arg(agent)::text,'')::uuid,
 '{}',nullif(sqlc.arg(epoch)::text,''),sqlc.arg(job)::jsonb,sqlc.arg(reference)::jsonb,sqlc.arg(account)::text::uuid,sqlc.arg(account)::text::uuid
FROM workflows w JOIN tenant_account_joins j ON j.tenant_id=w.tenant_id AND j.account_id=sqlc.arg(account)::text::uuid
 AND j.role IN ('owner','admin','editor')
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND w.id=sqlc.arg(workflow)::text::uuid AND w.version='draft'
ON CONFLICT (tenant_id,workflow_id,workflow_version,node_id) DO UPDATE SET
 binding_type=excluded.binding_type,agent_id=excluded.agent_id,current_snapshot_id=NULL,node_job_config='{}',
 updated_by=excluded.updated_by,updated_at=now(),binding_epoch=excluded.binding_epoch,
 original_reference=excluded.original_reference,external_job_config=excluded.external_job_config
WHERE workflow_agent_node_bindings.app_id=excluded.app_id;

-- name: PortableExternalJobs :many
SELECT node_id,original_reference,external_job_config FROM workflow_agent_node_bindings
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND workflow_id=sqlc.arg(workflow)::text::uuid AND workflow_version=sqlc.arg(version)
 AND current_snapshot_id IS NULL AND external_job_config<>'{}'::jsonb;
