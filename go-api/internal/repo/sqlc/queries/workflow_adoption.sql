-- Scan all retained paused runs. Check ownership, backing state, stop
-- requests and forms during validation so broken rows cannot disappear.
-- name: LegacyPauseIDs :many
SELECT r.id::text AS id
FROM workflow_runs r
WHERE r.status='paused' AND r.type IN ('workflow','chat')
 AND (sqlc.arg(cursor_id)::text='' OR r.id>nullif(sqlc.arg(cursor_id)::text,'')::uuid)
 AND NOT EXISTS(SELECT 1 FROM go_workflow_jobs j WHERE j.run_id=r.id)
ORDER BY r.id LIMIT 100;

-- name: LegacyPauseRun :one
SELECT r.id::text AS run_id,r.tenant_id::text AS tenant,r.app_id::text AS app,r.workflow_id::text AS workflow,
 r.created_by::text AS actor,replace(r.created_by_role,'_','-')::text AS actor_role,a.mode,
 coalesce(r.task_id::text,'')::text AS task,r.triggered_from,r.version,r.type,coalesce(r.graph,'')::text AS graph,
 coalesce(r.inputs,'{}')::text AS inputs,coalesce(r.outputs,'{}')::text AS outputs,r.created_at,
 r.total_tokens,coalesce(r.total_steps,0)::int AS steps,coalesce(r.exceptions_count,0)::int AS exceptions,r.elapsed_time,
 coalesce(m.conversation_id::text,'')::text AS conversation,coalesce(m.id::text,'')::text AS message,
 p.id::text AS pause_id,p.state_object_key
FROM workflow_runs r JOIN workflow_pauses p ON p.workflow_run_id=r.id AND p.workflow_id=r.workflow_id AND p.resumed_at IS NULL
JOIN apps a ON a.id=r.app_id AND a.tenant_id=r.tenant_id AND a.status='normal' AND a.mode IN ('workflow','advanced-chat')
LEFT JOIN messages m ON m.app_id=a.id AND m.workflow_run_id=r.id AND a.mode='advanced-chat'
WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.status='paused' AND r.stop_requested_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM go_workflow_jobs j WHERE j.run_id=r.id)
 AND ((r.created_by_role='account' AND EXISTS(SELECT 1 FROM tenant_account_joins t JOIN accounts u ON u.id=t.account_id
      WHERE t.tenant_id=r.tenant_id AND t.account_id=r.created_by AND u.status='active'))
  OR (replace(r.created_by_role,'_','-')='end-user' AND EXISTS(SELECT 1 FROM end_users e
      WHERE e.id=r.created_by AND e.app_id=r.app_id AND e.tenant_id=r.tenant_id)))
ORDER BY m.created_at DESC LIMIT 1;

-- name: LegacyPauseReasons :many
SELECT pr.form_id,pr.node_id,pr.type_ FROM workflow_pause_reasons pr WHERE pr.pause_id=sqlc.arg(pause_id)::text::uuid ORDER BY pr.created_at,pr.id;

-- name: BindLegacyPause :execrows
UPDATE workflow_runs r SET task_id=sqlc.arg(task)::text::uuid,
 connection_context=coalesce(r.connection_context,sqlc.narg(connection_context)::text)
FROM workflow_pauses p
WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
 AND r.workflow_id=sqlc.arg(workflow)::text::uuid AND r.created_by=sqlc.arg(actor)::text::uuid
 AND replace(r.created_by_role,'_','-')=sqlc.arg(actor_role)::text
 AND (r.task_id IS NULL OR r.task_id=sqlc.arg(task)::text::uuid)
 AND (r.connection_context IS NULL OR r.connection_context::jsonb=sqlc.narg(connection_context)::text::jsonb)
 AND r.status='paused' AND r.stop_requested_at IS NULL AND r.version=sqlc.arg(version_)::text AND r.graph=sqlc.arg(graph)::text
 AND p.workflow_run_id=r.id AND p.workflow_id=r.workflow_id AND p.id=sqlc.arg(pause_id)::text::uuid
 AND p.state_object_key=sqlc.arg(object_key)::text AND p.resumed_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM go_workflow_jobs j WHERE j.run_id=r.id);

-- name: InstallPausedExecution :execrows
INSERT INTO go_workflow_jobs(run_id,tenant_id,app_id,task_id,payload,state,pause_id,admitted_at,event_seq)
VALUES(sqlc.arg(run_id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(task)::text::uuid,
 sqlc.arg(payload)::bytea,'paused',sqlc.arg(pause_id)::text::uuid,now(),sqlc.arg(seq)::bigint)
ON CONFLICT DO NOTHING;
