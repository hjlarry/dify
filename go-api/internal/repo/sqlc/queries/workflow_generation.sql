-- name: RevisionChat :one
SELECT json_build_object('query',m.query,'answer',m.answer,'error',m.error)::text AS body,
       coalesce(m.error,'None')::text AS error_message
FROM messages m JOIN apps a ON a.id=m.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
ORDER BY m.created_at DESC,m.id DESC LIMIT 1;

-- name: RevisionNode :one
-- Keep the original order of JSON input keys and never send unrelated
-- output, credentials, account details or a whole execution to the editor.
SELECT n.node_type,n.status,n.error,
       coalesce(nullif(n.inputs,''),'null')::text AS inputs,
       coalesce(nullif(n.execution_metadata,'')::json->'agent_log','[]'::json)::text AS logs,
       coalesce(f.file_id::text,'')::text AS offload
FROM workflow_node_executions n
LEFT JOIN workflow_node_execution_offload f ON f.node_execution_id=n.id
    AND f.app_id=n.app_id AND f.tenant_id=n.tenant_id AND f.type='inputs'
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
  AND n.workflow_id=sqlc.arg(workflow)::text::uuid AND n.node_id=sqlc.arg(node)::text
  AND n.triggered_from<>'workflow-tool'
  AND (n.status<>'paused' OR (n.triggered_from='single-step'
     AND nullif(n.execution_metadata,'')::jsonb#>'{agent_log,external_wait}'='true'::jsonb))
ORDER BY n.created_at DESC,n.id DESC LIMIT 1;
