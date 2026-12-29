-- name: CandidateWorkflow :one
SELECT coalesce(w.id::text,'')::text AS workflow,coalesce(w.graph,'{}')::text AS graph
FROM apps a LEFT JOIN workflows w ON w.tenant_id=a.tenant_id AND w.app_id=a.id AND w.version='draft'
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.mode IN ('workflow','advanced-chat') AND a.status='normal'
ORDER BY w.updated_at DESC,w.id DESC LIMIT 1;

-- name: CandidateNodeJobs :many
-- Candidate labels use the stored binding snapshot, even for a roster
-- binding. Only the selected node needs a detached Soul.
SELECT b.node_id,b.node_job_config,coalesce(s.config_snapshot,'')::text AS config
FROM workflow_agent_node_bindings b
LEFT JOIN agents g ON b.node_id=sqlc.arg(node) AND g.tenant_id=b.tenant_id AND g.id=b.agent_id AND g.status='active'
 AND g.agent_kind='dify_agent' AND ((b.binding_type='roster_agent' AND g.scope='roster') OR
 (b.binding_type='inline_agent' AND g.scope='workflow_only' AND g.app_id=b.app_id AND g.workflow_id=b.workflow_id AND g.workflow_node_id=b.node_id))
LEFT JOIN agent_config_snapshots s ON g.id=s.agent_id AND g.tenant_id=s.tenant_id AND s.id=b.current_snapshot_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.app_id=sqlc.arg(app)::text::uuid
 AND b.workflow_id=sqlc.arg(workflow)::text::uuid AND b.workflow_version='draft' AND b.node_id=ANY(sqlc.arg(nodes)::text[]);

-- name: CandidateDraftVariables :many
SELECT node_id,name,value_type FROM workflow_draft_variables
WHERE app_id=sqlc.arg(app)::text::uuid AND user_id=sqlc.arg(account)::text::uuid
 AND node_id=ANY(sqlc.arg(nodes)::text[]) ORDER BY created_at DESC,id DESC;
