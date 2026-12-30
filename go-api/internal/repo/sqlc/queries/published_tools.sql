-- name: LockToolPublication :one
SELECT a.id::text AS app_id,coalesce(a.workflow_id::text,'')::text AS workflow_id
FROM apps a
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal' AND a.mode='workflow'
 AND a.id=coalesce(nullif(sqlc.arg(app)::text,'')::uuid,
    (SELECT t.app_id FROM tool_workflow_providers t WHERE t.tenant_id=a.tenant_id AND t.id=nullif(sqlc.arg(tool)::text,'')::uuid))
FOR UPDATE;

-- name: ToolPublicationGraph :one
SELECT w.version,w.graph,w.features
FROM workflows w
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND w.id=sqlc.arg(workflow)::text::uuid AND w.version NOT IN ('draft','')
 AND NOT EXISTS (SELECT 1 FROM workflows v WHERE v.tenant_id=w.tenant_id AND v.app_id=w.app_id AND v.version=w.version AND v.id<>w.id);

-- name: PublishWorkflowTool :one
INSERT INTO tool_workflow_providers(id,tenant_id,user_id,app_id,name,label,icon,description,parameter_configuration,privacy_policy,version)
VALUES (sqlc.arg(tool)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(actor)::text::uuid,sqlc.arg(app)::text::uuid,
 sqlc.arg(name),sqlc.arg(label),sqlc.arg(icon),sqlc.arg(description),sqlc.arg(parameters),sqlc.arg(privacy)::text,sqlc.arg(version))
RETURNING id::text AS id;

-- name: ReplaceWorkflowTool :execrows
UPDATE tool_workflow_providers SET name=sqlc.arg(name),label=sqlc.arg(label),icon=sqlc.arg(icon),
 description=sqlc.arg(description),parameter_configuration=sqlc.arg(parameters),privacy_policy=sqlc.arg(privacy)::text,
 version=sqlc.arg(version),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND id=sqlc.arg(tool)::text::uuid;

-- name: UnpublishWorkflowTool :execrows
DELETE FROM tool_workflow_providers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(tool)::text::uuid;

-- name: ClearStoredToolLabels :exec
DELETE FROM tool_label_bindings WHERE tool_id=sqlc.arg(tool) AND tool_type=sqlc.arg(kind);

-- name: BindStoredToolLabels :exec
INSERT INTO tool_label_bindings(tool_id,tool_type,label_name)
SELECT sqlc.arg(tool)::text,sqlc.arg(kind)::text,name FROM (SELECT DISTINCT unnest(sqlc.arg(labels)::text[]) AS name) AS label;
