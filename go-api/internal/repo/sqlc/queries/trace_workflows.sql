-- name: TraceWorkflowRecord :one
SELECT w.workflow_id::text AS workflow,w.created_by::text AS actor,w.status,w.version,w.triggered_from,
 w.inputs,w.outputs,w.error,w.elapsed_time,w.total_tokens::bigint AS total_tokens,w.created_at,w.finished_at,
 a.name AS app_name,t.name AS workspace_name,m.id AS message,m.conversation_id,
 m.created_at AS message_started,l.id AS log_id
FROM workflow_runs w JOIN apps a ON a.id=w.app_id AND a.tenant_id=w.tenant_id
JOIN tenants t ON t.id=w.tenant_id
LEFT JOIN LATERAL (
 SELECT msg.id,msg.conversation_id,msg.created_at FROM messages msg
 JOIN conversations c ON c.id=msg.conversation_id AND c.app_id=msg.app_id
 WHERE msg.app_id=w.app_id AND msg.workflow_run_id=w.id ORDER BY msg.created_at,msg.id LIMIT 1
) m ON true
LEFT JOIN LATERAL (
 SELECT log.id FROM workflow_app_logs log WHERE log.tenant_id=w.tenant_id
 AND log.app_id=w.app_id AND log.workflow_run_id=w.id ORDER BY log.created_at,log.id LIMIT 1
) l ON true
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND w.id=sqlc.arg(source)::text::uuid;

-- name: TraceWorkflowNodes :many
-- Follow verified workflow tool edges. A shared run identifier alone must
-- never expose the nodes or offloaded objects of another application.
WITH RECURSIVE selected AS (
 SELECT n.id, ''::text AS parent
 FROM workflow_node_executions n
 WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
 AND ((sqlc.arg(preview)::boolean AND n.id=sqlc.arg(source)::text::uuid)
 OR (NOT sqlc.arg(preview)::boolean AND n.workflow_run_id=sqlc.arg(source)::text::uuid
     AND n.triggered_from='workflow-run' AND n.status<>'paused'))
 UNION
 SELECT child.id,p.id::text AS parent
 FROM selected s JOIN workflow_node_executions p ON p.id=s.id
 JOIN workflow_node_executions child ON child.tenant_id=p.tenant_id
 AND child.workflow_run_id=p.workflow_run_id AND child.triggered_from='workflow-tool'
 AND child.triggered_from_workflow_id=p.workflow_id
 AND child.triggered_from_node_execution_id=coalesce(nullif(p.node_execution_id,''),p.id::text)
 WHERE NOT sqlc.arg(preview)::boolean AND p.node_type='tool' AND child.status<>'paused'
)
SELECT n.id::text AS execution,coalesce(nullif(n.node_execution_id,''),n.id::text)::text AS graph_execution,
 n.index AS node_index,n.workflow_id::text AS workflow,n.node_id,n.node_type,n.title,n.predecessor_node_id,
 n.status,n.error,n.created_at,n.finished_at,n.elapsed_time,n.inputs,n.process_data,n.outputs,n.execution_metadata,
 s.parent::text AS parent,coalesce(files.payloads,'[]'::json)::json AS payloads
FROM selected s JOIN workflow_node_executions n ON n.id=s.id
LEFT JOIN LATERAL (
 SELECT json_agg(json_build_object('kind',f.type,'key',u.key,'size',u.size)) AS payloads
 FROM workflow_node_execution_offload f LEFT JOIN upload_files u ON u.id=f.file_id AND u.tenant_id=f.tenant_id
 WHERE f.node_execution_id=n.id AND f.tenant_id=n.tenant_id AND f.app_id=n.app_id
) files ON true
ORDER BY n.created_at,n.index,n.id;

-- name: TraceDraftIdentity :one
SELECT n.created_by::text AS actor,a.name AS app_name,t.name AS workspace_name
FROM workflow_node_executions n
JOIN apps a ON a.id=n.app_id AND a.tenant_id=n.tenant_id
JOIN tenants t ON t.id=n.tenant_id
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
 AND n.id=sqlc.arg(source)::text::uuid AND n.triggered_from='single-step'
 AND n.workflow_run_id IS NULL AND n.finished_at IS NOT NULL;
