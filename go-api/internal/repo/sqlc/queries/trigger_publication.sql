-- Publication holds the application row lock. Draft saves may allocate
-- webhook IDs but only a publication can remove an existing public route.
-- name: BindWorkflowWebhook :exec
INSERT INTO workflow_webhook_triggers (tenant_id,app_id,node_id,webhook_id,created_by)
SELECT a.tenant_id,a.id,sqlc.arg(node_id),sqlc.arg(webhook_id),coalesce(a.created_by,sqlc.arg(actor)::text::uuid)
FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.mode='workflow'
ON CONFLICT(app_id,node_id) DO NOTHING;

-- name: BindWorkflowPlugin :exec
INSERT INTO workflow_plugin_triggers (tenant_id,app_id,node_id,provider_id,event_name,subscription_id)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(node_id),sqlc.arg(provider_id),sqlc.arg(event_name),sqlc.arg(subscription_id))
ON CONFLICT (app_id,node_id) DO UPDATE SET provider_id=excluded.provider_id,event_name=excluded.event_name,
 subscription_id=excluded.subscription_id,updated_at=now()
WHERE workflow_plugin_triggers.tenant_id=excluded.tenant_id;

-- name: BindWorkflowSchedule :exec
INSERT INTO workflow_schedule_plans(tenant_id,app_id,node_id,cron_expression,timezone,next_run_at)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(node_id),sqlc.arg(expression),sqlc.arg(zone),sqlc.arg(next_run)::timestamp)
ON CONFLICT (app_id,node_id) DO UPDATE SET cron_expression=excluded.cron_expression,timezone=excluded.timezone,
 next_run_at=excluded.next_run_at,updated_at=now()
WHERE workflow_schedule_plans.tenant_id=excluded.tenant_id;

-- name: PublishAppTrigger :exec
WITH existing AS (
 UPDATE app_triggers t SET title=coalesce(nullif(sqlc.arg(title)::text,''),t.title),
  provider_name=sqlc.arg(provider)::text,trigger_type=sqlc.arg(kind)::text,updated_at=now()
 WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid AND t.node_id=sqlc.arg(node_id)::text
 RETURNING id
)
INSERT INTO app_triggers(tenant_id,app_id,node_id,trigger_type,title,provider_name,status,updated_at)
SELECT sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(node_id)::text,sqlc.arg(kind)::text,
       sqlc.arg(title)::text,sqlc.arg(provider)::text,'enabled',now()
WHERE NOT EXISTS (SELECT 1 FROM existing);

-- name: PruneAppTriggers :exec
WITH webhooks AS (
 DELETE FROM workflow_webhook_triggers w
 WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND NOT coalesce(w.node_id=ANY(sqlc.arg(webhook_nodes)::text[]),false)
), plugins AS (
 DELETE FROM workflow_plugin_triggers p
 WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND NOT coalesce(p.node_id=ANY(sqlc.arg(plugin_nodes)::text[]),false)
), schedules AS (
 DELETE FROM workflow_schedule_plans s
 WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.app_id=sqlc.arg(app)::text::uuid
 AND s.node_id<>sqlc.arg(schedule_node)::text
)
DELETE FROM app_triggers a
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.app_id=sqlc.arg(app)::text::uuid
AND NOT coalesce(a.node_id=ANY(sqlc.arg(active_nodes)::text[]),false);

-- name: WorkflowWebhook :one
SELECT id::text AS id,node_id,webhook_id,created_at FROM workflow_webhook_triggers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND node_id=sqlc.arg(node_id);

-- name: AppTriggerList :many
SELECT * FROM app_triggers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
ORDER BY created_at DESC,id DESC;

-- name: EnableAppTrigger :one
UPDATE app_triggers SET status=CASE WHEN sqlc.arg(enabled)::boolean THEN 'enabled' ELSE 'disabled' END,
 updated_at=CASE WHEN (sqlc.arg(enabled)::boolean AND status='enabled') OR (NOT sqlc.arg(enabled)::boolean AND status='disabled')
 THEN updated_at ELSE now() END
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND id=sqlc.arg(trigger_id)::text::uuid
RETURNING *;
