-- name: WorkflowOutputHeader :one
-- Use the graph recorded for this run even if the draft has since changed.
-- An unavailable Agent falls back to inference from the persisted outputs.
SELECT r.id::text AS run_id,r.status,coalesce(j.event_seq,0)::bigint AS event_seq,coalesce(r.graph,'')::text AS graph,
 coalesce((SELECT json_object_agg(b.node_id,b.node_job_config)
  FROM workflow_agent_node_bindings b
  JOIN agents a ON a.tenant_id=b.tenant_id AND a.id=b.agent_id AND a.status='active' AND a.agent_kind='dify_agent'
  JOIN agent_config_snapshots c ON c.tenant_id=a.tenant_id AND c.agent_id=a.id
   AND c.id=CASE WHEN b.binding_type='roster_agent' THEN a.active_config_snapshot_id ELSE b.current_snapshot_id END
  WHERE b.tenant_id=r.tenant_id AND b.app_id=r.app_id AND b.workflow_id=r.workflow_id
   AND (sqlc.arg(node)::text='' OR b.node_id=sqlc.arg(node))
   AND (b.binding_type<>'roster_agent' OR (a.scope='roster'
    AND (NOT (a.source='agent_app' OR (a.source='imported' AND a.app_id IS NOT NULL)) OR EXISTS (
      SELECT 1 FROM agent_config_revisions v WHERE v.tenant_id=a.tenant_id AND v.agent_id=a.id AND v.current_snapshot_id=c.id
       AND v.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))))),'{}'::json)::json AS jobs
FROM workflow_runs r LEFT JOIN go_workflow_jobs j ON j.tenant_id=r.tenant_id AND j.app_id=r.app_id AND j.run_id=r.id
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.id=sqlc.arg(run_id)::text::uuid;

-- name: WorkflowOutputRecords :many
SELECT DISTINCT ON (n.node_id) n.node_id,n.node_type,n.title,n.status,n.created_at,n.finished_at,
 coalesce(n.outputs,'')::text AS outputs,coalesce(n.execution_metadata,'')::text AS metadata
FROM workflow_node_executions n
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
 AND n.workflow_run_id=sqlc.arg(run_id)::text::uuid AND n.triggered_from<>'workflow-tool'
 AND (sqlc.arg(node)::text='' OR n.node_id=sqlc.arg(node))
ORDER BY n.node_id,n.index DESC,n.created_at DESC,n.id DESC;

-- name: WorkflowOutputChanges :many
-- Node notifications contain identifiers only. The app viewer must never
-- receive private chunks or tool payloads from someone else's run stream.
SELECT r.status,coalesce(j.event_seq,0)::bigint AS event_seq,coalesce(e.seq,0)::bigint AS seq,
 coalesce(convert_from(e.body,'UTF8')::json->'data'->>'node_id','')::text AS node_id
FROM workflow_runs r
LEFT JOIN go_workflow_jobs j ON j.tenant_id=r.tenant_id AND j.app_id=r.app_id AND j.run_id=r.id
LEFT JOIN go_workflow_events e ON e.tenant_id=j.tenant_id AND e.app_id=j.app_id AND e.run_id=j.run_id
 AND e.seq>sqlc.arg(after_seq)::bigint AND e.seq<=j.event_seq
 AND e.kind IN ('node_started','node_finished','node_retry','iteration_started','iteration_completed','loop_started','loop_completed')
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.id=sqlc.arg(run_id)::text::uuid
ORDER BY e.seq LIMIT sqlc.arg(page_size)::int;
