-- name: LockDueWorkflowSchedules :many
SELECT p.id::text AS id,p.tenant_id::text AS tenant,p.app_id::text AS app,p.node_id,p.cron_expression,p.timezone,
       w.id::text AS workflow,owner.account_id::text AS actor
FROM workflow_schedule_plans p
JOIN apps a ON a.id=p.app_id AND a.tenant_id=p.tenant_id AND a.mode='workflow' AND a.status='normal'
JOIN workflows w ON w.id=a.workflow_id AND w.tenant_id=a.tenant_id AND w.app_id=a.id AND w.version<>'draft'
JOIN LATERAL (
 SELECT m.account_id FROM tenant_account_joins m JOIN accounts u ON u.id=m.account_id AND u.status='active'
 WHERE m.tenant_id=p.tenant_id AND m.role IN ('owner','admin')
 ORDER BY (m.role='owner') DESC,m.id LIMIT 1
) owner ON true
WHERE p.next_run_at<=sqlc.arg(due)::timestamp
AND EXISTS(SELECT 1 FROM app_triggers t WHERE t.app_id=p.app_id AND t.tenant_id=p.tenant_id
 AND t.node_id=p.node_id AND t.trigger_type='trigger-schedule' AND t.status='enabled')
ORDER BY p.next_run_at,p.id
LIMIT sqlc.arg(batch_size) FOR UPDATE OF p SKIP LOCKED;

-- name: AdvanceWorkflowSchedule :exec
UPDATE workflow_schedule_plans SET next_run_at=sqlc.narg(next_at)::timestamp,updated_at=now()
WHERE id=sqlc.arg(plan_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: AddPendingTrigger :exec
INSERT INTO workflow_trigger_logs(id,tenant_id,app_id,workflow_id,root_node_id,trigger_metadata,trigger_type,trigger_data,
 inputs,status,queue_name,celery_task_id,retry_count,created_by_role,created_by,triggered_at)
VALUES(sqlc.arg(log_id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(workflow)::text::uuid,
       sqlc.arg(node_id)::text,sqlc.arg(metadata),sqlc.arg(kind),sqlc.arg(payload),sqlc.arg(inputs),'pending','go-trigger',
       sqlc.arg(task)::text,0,sqlc.arg(actor_role),sqlc.arg(actor),now());

-- name: RecoverPendingTriggers :many
WITH old AS (
 SELECT id FROM workflow_trigger_logs
 WHERE status='pending' AND queue_name='go-trigger' AND workflow_run_id IS NULL
 AND triggered_at < now() - interval '2 minutes'
 ORDER BY triggered_at,id LIMIT sqlc.arg(batch_size) FOR UPDATE SKIP LOCKED
)
UPDATE workflow_trigger_logs l SET triggered_at=now(),retry_count=l.retry_count+1,celery_task_id=gen_random_uuid()::text
FROM old WHERE l.id=old.id AND l.status='pending'
RETURNING l.id::text AS log_id,l.celery_task_id::text AS task,l.tenant_id::text AS tenant,l.app_id::text AS app,
 l.workflow_id::text AS workflow,l.trigger_type,l.root_node_id::text AS node_id,l.inputs,l.created_by_role,l.created_by,
 coalesce((SELECT d.reservation FROM go_trigger_deliveries d WHERE d.id=l.id AND d.state='admitting'),'')::text AS reservation,
 coalesce((SELECT u.session_id FROM end_users u WHERE u.tenant_id=l.tenant_id AND u.app_id=l.app_id AND u.type='trigger'
  AND u.id::text=l.created_by),'')::text AS actor_session;

-- name: RejectPendingTrigger :execrows
UPDATE workflow_trigger_logs SET status=sqlc.arg(status),error=sqlc.arg(failure)::text,finished_at=now()
WHERE id=sqlc.arg(log_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
AND celery_task_id=sqlc.arg(task)::text AND status='pending' AND queue_name='go-trigger' AND workflow_run_id IS NULL;

-- name: RateLimitAppTriggers :exec
UPDATE app_triggers SET status='rate_limited',updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND status='enabled';

-- name: ResolveWebhookRoute :one
SELECT h.tenant_id::text AS tenant,h.app_id::text AS app,h.node_id,
 coalesce(t.status,'')::text AS status,coalesce(w.id::text,'')::text AS workflow,coalesce(w.graph,'')::text AS graph
FROM workflow_webhook_triggers h
JOIN apps a ON a.id=h.app_id AND a.tenant_id=h.tenant_id AND a.mode='workflow' AND a.status='normal'
LEFT JOIN app_triggers t ON t.app_id=h.app_id AND t.tenant_id=h.tenant_id AND t.node_id=h.node_id
 AND t.trigger_type='trigger-webhook'
LEFT JOIN workflows w ON w.app_id=a.id AND w.tenant_id=a.tenant_id
 AND (CASE WHEN sqlc.arg(debug)::boolean THEN w.version='draft'
      ELSE w.id=a.workflow_id AND w.version<>'draft' END)
WHERE h.webhook_id=sqlc.arg(webhook_id)::text
ORDER BY w.created_at DESC LIMIT 1;

-- name: InsertWebhookFile :execrows
INSERT INTO tool_files(id,user_id,tenant_id,file_key,mimetype,name,size)
SELECT sqlc.arg(file_id)::text::uuid,u.id,u.tenant_id,sqlc.arg(object_key),sqlc.arg(media),sqlc.arg(name),sqlc.arg(size)::integer
FROM end_users u
WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid AND u.app_id=sqlc.arg(app)::text::uuid
AND u.id=sqlc.arg(actor)::text::uuid AND u.type='trigger' AND u.account_id IS NULL
AND EXISTS (SELECT 1 FROM workflow_webhook_triggers h WHERE h.webhook_id=sqlc.arg(webhook_id)
 AND h.app_id=u.app_id AND h.tenant_id=u.tenant_id AND h.node_id=sqlc.arg(node_id));
