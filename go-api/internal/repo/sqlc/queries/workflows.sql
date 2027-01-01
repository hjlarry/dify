-- name: LockDraft :one
SELECT w.* FROM workflows w
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid AND w.version='draft'
ORDER BY w.updated_at DESC,w.id DESC LIMIT 1 FOR UPDATE;

-- name: LockWorkflowVersion :one
SELECT w.* FROM workflows w
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid AND w.id=sqlc.arg(workflow)::text::uuid
FOR UPDATE;

-- name: WorkflowRecords :many
SELECT sqlc.embed(w),
      -- Read the graph, its jobs and roster availability at the same revision.
      (
        SELECT jsonb_object_agg(b.node_id,jsonb_build_object(
          'binding',jsonb_build_object('binding_type',b.binding_type,'agent_id',b.agent_id,'current_snapshot_id',b.current_snapshot_id),
          'external',jsonb_build_object('binding_type',b.binding_type,'agent_id',b.agent_id,'binding_epoch',b.binding_epoch,'original_reference',b.original_reference),
          'external_job',b.external_job_config,
          'job',b.node_job_config,'unavailable',b.binding_type='roster_agent' AND NOT EXISTS (
            SELECT 1 FROM agents g JOIN agent_config_snapshots v ON v.tenant_id=g.tenant_id
              AND v.agent_id=g.id AND v.id=g.active_config_snapshot_id
            WHERE g.tenant_id=b.tenant_id AND g.id=b.agent_id AND g.scope='roster'
              AND g.agent_kind='dify_agent' AND g.status='active'
              AND ((g.source<>'agent_app' AND (g.source<>'imported' OR g.app_id IS NULL)) OR EXISTS (
                SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
                  AND r.current_snapshot_id=v.id AND r.operation IN
                    ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))
          )))
        FROM workflow_agent_node_bindings b
        WHERE b.tenant_id=w.tenant_id AND b.app_id=w.app_id AND b.workflow_id=w.id AND b.workflow_version=w.version
          AND ((sqlc.arg(selection)::text='draft' AND w.version='draft')
               OR (b.current_snapshot_id IS NULL AND b.external_job_config<>'{}'::jsonb))
      )::jsonb AS draft_bindings,
      (SELECT jsonb_build_object('id',u.id,'name',u.name,'email',u.email) FROM accounts u WHERE u.id=w.created_by)::jsonb AS creator,
      (SELECT jsonb_build_object('id',u.id,'name',u.name,'email',u.email) FROM accounts u WHERE u.id=w.updated_by)::jsonb AS editor,
      EXISTS (SELECT 1 FROM tool_workflow_providers tp WHERE tp.tenant_id=w.tenant_id AND tp.app_id=w.app_id) AS tool_published
FROM workflows w JOIN apps a ON a.tenant_id=w.tenant_id AND w.app_id=a.id
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
    AND a.mode IN ('advanced-chat','workflow')
    AND CASE sqlc.arg(selection)::text
        WHEN 'draft' THEN w.version='draft'
        WHEN 'publish' THEN w.id=a.workflow_id AND w.version<>'draft'
        WHEN 'versions' THEN a.workflow_id IS NOT NULL
        ELSE w.id::text=sqlc.arg(selection)::text
    END
    AND (NOT sqlc.arg(named_only)::boolean OR w.marked_name<>'')
    AND (sqlc.arg(creator_id)::text='' OR w.created_by::text=sqlc.arg(creator_id)::text)
ORDER BY (w.version='draft') DESC, w.created_at DESC, w.id DESC
LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(page_offset)::int;

-- name: InsertDraft :one
INSERT INTO workflows(tenant_id,app_id,type,graph,features,version,created_by,updated_at,environment_variables,conversation_variables)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(workflow_type)::text,sqlc.arg(graph),sqlc.arg(features),
       'draft',sqlc.arg(account)::text::uuid,now(),sqlc.arg(environment_variables),sqlc.arg(conversation_variables))
RETURNING *;

-- name: UpdateDraft :one
UPDATE workflows SET graph=sqlc.arg(graph),features=sqlc.arg(features),updated_by=sqlc.arg(account)::text::uuid,
    updated_at=clock_timestamp(),environment_variables=sqlc.arg(environment_variables),conversation_variables=sqlc.arg(conversation_variables)
WHERE id=sqlc.arg(workflow)::text::uuid AND version='draft'
    AND tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
RETURNING *;

-- name: AppModified :exec
UPDATE apps SET updated_at=clock_timestamp(),updated_by=sqlc.arg(account)::text::uuid
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(app)::text::uuid;

-- name: TenantPublicKey :one
SELECT coalesce(encrypt_public_key,'')::text AS public_key FROM tenants WHERE id=sqlc.arg(tenant)::text::uuid;

-- name: WorkflowToolStatus :one
SELECT EXISTS (SELECT 1 FROM tool_workflow_providers t
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid
AND (sqlc.arg(version)::text='' OR t.version=sqlc.arg(version)::text)) AS published;

-- name: NextWorkflowNumber :one
INSERT INTO workflow_version_counters(app_id,last_version_number)
SELECT a.id,coalesce((SELECT max(w.version_number) FROM workflows w WHERE w.tenant_id=a.tenant_id AND w.app_id=a.id),0)+1
FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
ON CONFLICT(app_id) DO UPDATE SET last_version_number=workflow_version_counters.last_version_number+1
RETURNING last_version_number;

-- name: PublishWorkflow :one
INSERT INTO workflows(tenant_id,app_id,type,version,graph,features,created_by,created_at,updated_at,environment_variables,
    conversation_variables,marked_name,marked_comment,kind,version_number)
SELECT w.tenant_id,w.app_id,w.type,sqlc.arg(version),w.graph,w.features,sqlc.arg(account)::text::uuid,
    clock_timestamp(),clock_timestamp(),w.environment_variables,w.conversation_variables,
    sqlc.arg(marked_name),sqlc.arg(marked_comment),coalesce(active.kind,'standard'),sqlc.arg(number)::int
FROM workflows w JOIN apps a ON a.id=w.app_id AND a.tenant_id=w.tenant_id
LEFT JOIN workflows active ON active.id=a.workflow_id AND active.tenant_id=a.tenant_id AND active.app_id=a.id AND active.version<>'draft'
WHERE w.id=sqlc.arg(draft)::text::uuid AND w.version='draft'
  AND w.app_id=sqlc.arg(app)::text::uuid AND w.tenant_id=sqlc.arg(tenant)::text::uuid
RETURNING *;

-- name: SetActiveWorkflow :execrows
UPDATE apps a SET workflow_id=w.id, updated_by=sqlc.arg(account)::text::uuid, updated_at=clock_timestamp()
FROM workflows w WHERE w.id=sqlc.arg(workflow)::text::uuid AND w.app_id=a.id AND w.tenant_id=a.tenant_id AND w.version<>'draft'
AND a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: MarkWorkflow :one
UPDATE workflows SET
    marked_name=coalesce(sqlc.narg(marked_name)::text,marked_name),
    marked_comment=coalesce(sqlc.narg(marked_comment)::text,marked_comment),
    updated_by=sqlc.arg(account)::text::uuid,updated_at=clock_timestamp()
WHERE id=sqlc.arg(workflow)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
RETURNING *;

-- name: RemoveWorkflow :execrows
DELETE FROM workflows w WHERE w.id=sqlc.arg(workflow)::text::uuid AND w.tenant_id=sqlc.arg(tenant)::text::uuid
AND w.app_id=sqlc.arg(app)::text::uuid AND w.version<>'draft'
AND NOT EXISTS (SELECT 1 FROM apps a WHERE a.tenant_id=w.tenant_id AND a.workflow_id=w.id);

-- name: DropWorkflowBindings :exec
DELETE FROM workflow_agent_node_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid
AND app_id=sqlc.arg(app)::text::uuid AND workflow_id=sqlc.arg(workflow)::text::uuid AND workflow_version=sqlc.arg(version);

-- name: PrefillConversation :exec
INSERT INTO workflow_draft_variables(app_id,user_id,node_id,name,description,selector,value_type,value,visible,editable)
SELECT a.id,sqlc.arg(account)::text::uuid,'conversation',sqlc.arg(name),sqlc.arg(description),sqlc.arg(selector),
       sqlc.arg(value_type),sqlc.arg(value),true,true
FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
ON CONFLICT (app_id,user_id,node_id,name) DO NOTHING;

-- name: DebugConversation :many
SELECT v.id::text AS id,v.name,v.description,v.selector,v.value_type,v.value,v.visible,v.file_id,
       (v.last_edited_at IS NOT NULL)::boolean AS edited
FROM workflow_draft_variables v JOIN apps a ON a.id=v.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
AND v.user_id=sqlc.arg(account)::text::uuid AND v.node_id='conversation'
ORDER BY v.created_at,v.id;

-- name: DraftEnvironment :one
SELECT w.environment_variables FROM workflows w
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid AND w.version='draft'
ORDER BY w.updated_at DESC,w.id DESC LIMIT 1;

-- name: PublishedVersions :many
SELECT w.id, w.marked_name, w.marked_comment, w.created_by, w.created_at,
       (a.workflow_id=w.id)::boolean AS is_current
FROM workflows w JOIN apps a ON a.id=w.app_id AND a.tenant_id=w.tenant_id
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
  AND a.workflow_id IS NOT NULL AND w.version<>'draft'
  AND (NOT sqlc.arg(named_only)::boolean OR w.marked_name<>'')
ORDER BY w.created_at DESC, w.id DESC
LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(page_offset)::bigint;

-- Fetch both revisions, surface flags and the last draft test in one snapshot.
-- Compare timestamps in PostgreSQL before converting to API epoch seconds.
-- name: ReleaseSnapshot :many
SELECT sqlc.embed(w),a.mode,a.enable_site,a.enable_api,
 CASE WHEN w.version='draft' AND r.status='succeeded' AND r.created_at>=w.updated_at
   THEN coalesce(r.graph,'') ELSE '' END::text AS tested_graph
FROM apps a
JOIN workflows w ON w.tenant_id=a.tenant_id AND w.app_id=a.id
LEFT JOIN LATERAL (
 SELECT x.status,x.graph,x.created_at FROM workflow_runs x
 WHERE x.tenant_id=a.tenant_id AND x.app_id=a.id AND x.triggered_from='debugging'
 ORDER BY x.created_at DESC,x.id DESC LIMIT 1
) r ON true
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND a.mode IN ('advanced-chat','workflow') AND (w.version='draft' OR w.id=a.workflow_id)
ORDER BY w.updated_at DESC,w.id DESC;
