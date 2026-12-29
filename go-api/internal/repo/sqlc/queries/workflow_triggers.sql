-- name: LinkTriggerRun :execrows
-- Called with the application locked in the run admission transaction.
UPDATE workflow_trigger_logs l
SET status='queued',workflow_run_id=sqlc.arg(run_id)::text::uuid
FROM apps a
WHERE l.id=sqlc.arg(log_id)::text::uuid AND l.tenant_id=sqlc.arg(tenant)::text::uuid AND l.app_id=sqlc.arg(app)::text::uuid
AND a.tenant_id=l.tenant_id AND a.id=l.app_id AND a.workflow_id=l.workflow_id AND a.mode='workflow' AND a.status='normal'
AND l.workflow_id=sqlc.arg(workflow)::text::uuid AND l.root_node_id=sqlc.arg(node_id)::text
AND l.trigger_type=sqlc.arg(kind)::text AND l.created_by=sqlc.arg(actor)::text AND l.created_by_role=sqlc.arg(actor_role)::text
AND l.queue_name='go-trigger' AND l.celery_task_id=sqlc.arg(task)::text AND l.status='pending' AND l.workflow_run_id IS NULL
AND ((l.created_by_role='account' AND EXISTS(
      SELECT 1 FROM tenant_account_joins m WHERE m.tenant_id=l.tenant_id AND m.account_id=sqlc.arg(actor)::text::uuid
      AND m.role IN ('owner','admin')))
  OR (l.created_by_role='end_user' AND EXISTS(
      SELECT 1 FROM end_users u WHERE u.tenant_id=l.tenant_id AND u.app_id=l.app_id AND u.id=sqlc.arg(actor)::text::uuid AND u.type='trigger')))
AND EXISTS(SELECT 1 FROM app_triggers t WHERE t.tenant_id=l.tenant_id AND t.app_id=l.app_id AND t.node_id=l.root_node_id
           AND t.trigger_type=l.trigger_type AND t.status='enabled' FOR SHARE);

-- name: ProjectTriggerRun :exec
UPDATE workflow_trigger_logs l SET
 status=CASE r.status WHEN 'partial-succeeded' THEN 'succeeded' WHEN 'stopped' THEN 'failed' ELSE r.status END,
 outputs=r.outputs,error=r.error,elapsed_time=r.elapsed_time,total_tokens=r.total_tokens,
 triggered_at=coalesce(l.triggered_at,now()),finished_at=r.finished_at
FROM workflow_runs r
WHERE l.workflow_run_id=r.id AND l.tenant_id=r.tenant_id AND l.app_id=r.app_id AND l.workflow_id=r.workflow_id
AND l.tenant_id=sqlc.arg(tenant)::text::uuid AND l.app_id=sqlc.arg(app)::text::uuid AND l.workflow_run_id=sqlc.arg(run_id)::text::uuid;
