-- name: RuntimeForm :one
SELECT f.id::text AS id,f.tenant_id::text AS tenant,f.app_id::text AS app,f.workflow_run_id::text AS run_id,
 coalesce(f.conversation_id::text,'')::text AS conversation,f.node_id,f.created_at,f.expiration_time,
 f.form_definition,f.rendered_content,f.status,coalesce(f.selected_action_id,'')::text AS action,
 coalesce(f.submitted_data,'{}')::text AS submitted_data
FROM human_input_forms f
WHERE f.id=sqlc.arg(form_id)::text::uuid AND f.form_kind='runtime'
 AND f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.app_id=sqlc.arg(app)::text::uuid AND f.workflow_run_id=sqlc.arg(run_id)::text::uuid;

-- name: RuntimeFormRecipients :many
SELECT r.id::text AS id,r.recipient_type,r.recipient_payload,r.access_token
FROM human_input_form_recipients r WHERE r.form_id=sqlc.arg(form_id)::text::uuid ORDER BY r.created_at,r.id;

-- name: FindRuntimeRecipient :one
SELECT f.id::text AS id,f.tenant_id::text AS tenant,f.app_id::text AS app,f.workflow_run_id::text AS run_id,
 r.id::text AS recipient,r.recipient_type,r.recipient_payload
FROM human_input_form_recipients r JOIN human_input_forms f ON f.id=r.form_id
WHERE r.access_token=sqlc.arg(token_)::text AND f.form_kind='runtime' AND f.workflow_run_id IS NOT NULL;

-- name: CreateWorkflowForm :exec
INSERT INTO human_input_forms(id,created_at,tenant_id,app_id,workflow_run_id,conversation_id,node_id,form_kind,
 form_definition,rendered_content,status,expiration_time)
VALUES(sqlc.arg(form_id)::text::uuid,sqlc.arg(created)::timestamp,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,
 nullif(sqlc.arg(run_id)::text,'')::uuid,nullif(sqlc.arg(conversation)::text,'')::uuid,sqlc.arg(node)::text,
 CASE WHEN sqlc.arg(run_id)::text='' THEN 'delivery_test' ELSE 'runtime' END,
 sqlc.arg(definition)::text,sqlc.arg(content)::text,'waiting',sqlc.arg(expires)::timestamp);

-- name: AddFormDelivery :exec
INSERT INTO human_input_form_deliveries(id,form_id,delivery_method_type,delivery_config_id,channel_payload)
VALUES(sqlc.arg(delivery)::text::uuid,sqlc.arg(form_id)::text::uuid,sqlc.arg(method)::text,
 nullif(sqlc.arg(config)::text,'')::uuid,sqlc.arg(payload)::text);

-- name: AddFormRecipient :exec
INSERT INTO human_input_form_recipients(id,form_id,delivery_id,recipient_type,recipient_payload,access_token)
VALUES(sqlc.arg(recipient)::text::uuid,sqlc.arg(form_id)::text::uuid,sqlc.arg(delivery)::text::uuid,
 sqlc.arg(kind)::text,sqlc.arg(payload)::text,sqlc.arg(token_)::text);

-- name: LockFormExecution :one
SELECT j.state,coalesce(j.pause_id::text,'')::text AS pause_id,(r.stop_requested_at IS NOT NULL)::boolean AS stopping
FROM go_workflow_jobs j JOIN workflow_runs r ON r.id=j.run_id AND r.tenant_id=j.tenant_id AND r.app_id=j.app_id AND r.task_id=j.task_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid AND j.run_id=sqlc.arg(run_id)::text::uuid
FOR UPDATE OF j,r;

-- name: AcceptRuntimeForm :execrows
UPDATE human_input_forms f SET status='submitted',updated_at=clock_timestamp(),submitted_at=clock_timestamp(),
 selected_action_id=sqlc.arg(action)::text,submitted_data=sqlc.arg(data_)::text,
 completed_by_recipient_id=u.id,submission_user_id=nullif(sqlc.arg(account)::text,'')::uuid,
 submission_end_user_id=nullif(sqlc.arg(end_user)::text,'')::uuid
FROM human_input_form_recipients u,workflow_pause_reasons p
WHERE f.id=sqlc.arg(form_id)::text::uuid AND f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.app_id=sqlc.arg(app)::text::uuid
 AND f.workflow_run_id=sqlc.arg(run_id)::text::uuid AND f.form_kind='runtime' AND f.status='waiting'
 AND u.form_id=f.id AND u.id=sqlc.arg(recipient)::text::uuid AND u.access_token=sqlc.arg(token_)::text
 AND p.pause_id=sqlc.arg(pause_id)::text::uuid AND p.form_id=f.id::text AND p.node_id=f.node_id
 AND f.expiration_time>clock_timestamp() AT TIME ZONE 'UTC'
 AND (sqlc.arg(global_secs)::bigint<=0 OR f.created_at+sqlc.arg(global_secs)::bigint*interval '1 second'>clock_timestamp() AT TIME ZONE 'UTC');

-- name: ExpireRunForms :exec
UPDATE human_input_forms f SET status='expired',updated_at=clock_timestamp()
WHERE f.workflow_run_id=sqlc.arg(run_id)::text::uuid AND f.tenant_id=sqlc.arg(tenant)::text::uuid
 AND f.app_id=sqlc.arg(app)::text::uuid AND f.status='waiting' AND f.form_kind='runtime';

-- name: RetirePauseReasons :exec
DELETE FROM workflow_pause_reasons p WHERE p.pause_id=sqlc.arg(pause_id)::text::uuid;

-- name: RetireOldPause :execrows
DELETE FROM workflow_pauses p WHERE p.workflow_run_id=sqlc.arg(run_id)::text::uuid AND p.workflow_id=sqlc.arg(workflow)::text::uuid
 AND p.id=sqlc.arg(pause_id)::text::uuid AND p.resumed_at IS NOT NULL;

-- name: AddRunPause :exec
INSERT INTO workflow_pauses(id,workflow_id,workflow_run_id,state_object_key)
VALUES(sqlc.arg(pause_id)::text::uuid,sqlc.arg(workflow)::text::uuid,sqlc.arg(run_id)::text::uuid,sqlc.arg(object_key)::text);

-- name: AddPauseForm :exec
INSERT INTO workflow_pause_reasons(id,pause_id,type_,form_id,node_id,message)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(pause_id)::text::uuid,'hitl_required',sqlc.arg(form_id)::text,sqlc.arg(node)::text,'');

-- name: ReadRunPause :one
SELECT p.id::text AS id,p.workflow_id::text AS workflow,p.workflow_run_id::text AS run_id,p.state_object_key,p.resumed_at
FROM workflow_pauses p WHERE p.workflow_run_id=sqlc.arg(run_id)::text::uuid AND p.workflow_id=sqlc.arg(workflow)::text::uuid
 AND p.id=sqlc.arg(pause_id)::text::uuid;

-- name: MarkPauseResumed :execrows
UPDATE workflow_pauses p SET resumed_at=clock_timestamp(),updated_at=clock_timestamp()
WHERE p.workflow_run_id=sqlc.arg(run_id)::text::uuid AND p.id=sqlc.arg(pause_id)::text::uuid AND p.resumed_at IS NULL;

-- name: WakePausedExecution :execrows
UPDATE go_workflow_jobs j SET state='ready',available_at=clock_timestamp()
WHERE j.run_id=sqlc.arg(run_id)::text::uuid AND j.state='paused' AND j.pause_id=sqlc.arg(pause_id)::text::uuid;

-- name: SchedulePausedRun :execrows
UPDATE workflow_runs r SET status='scheduled' WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.status='paused' AND r.stop_requested_at IS NULL;

-- name: NextFormDeadline :one
SELECT j.run_id::text AS run_id,j.pause_id::text AS pause_id,j.tenant_id::text AS tenant,j.app_id::text AS app,
 f.node_id,(f.status='expired' OR (f.status='waiting' AND sqlc.arg(global_secs)::bigint>0
   AND f.created_at+sqlc.arg(global_secs)::bigint*interval '1 second'<=now() AT TIME ZONE 'UTC'))::boolean AS is_global
FROM go_workflow_jobs j JOIN workflow_runs r ON r.id=j.run_id AND r.tenant_id=j.tenant_id AND r.app_id=j.app_id AND r.task_id=j.task_id
JOIN workflow_pauses p ON p.id=j.pause_id AND p.workflow_run_id=j.run_id AND p.workflow_id=r.workflow_id AND p.resumed_at IS NULL
JOIN workflow_pause_reasons pr ON pr.pause_id=p.id
JOIN human_input_forms f ON f.id::text=pr.form_id AND f.workflow_run_id=j.run_id AND f.node_id=pr.node_id AND f.tenant_id=j.tenant_id AND f.app_id=j.app_id
WHERE j.state='paused' AND r.status='paused' AND r.stop_requested_at IS NULL AND f.form_kind='runtime'
 AND (f.status IN ('timeout','submitted','expired') OR (f.status='waiting' AND
 (f.expiration_time<=now() AT TIME ZONE 'UTC' OR (sqlc.arg(global_secs)::bigint>0 AND f.created_at+sqlc.arg(global_secs)::bigint*interval '1 second'<=now() AT TIME ZONE 'UTC'))))
ORDER BY is_global DESC,f.expiration_time,j.run_id LIMIT 1 FOR UPDATE OF j,r SKIP LOCKED;

-- name: TimeoutPauseForms :exec
UPDATE human_input_forms f SET status='timeout',updated_at=clock_timestamp()
FROM workflow_pause_reasons pr
WHERE f.workflow_run_id=sqlc.arg(run_id)::text::uuid AND f.form_kind='runtime' AND f.status='waiting'
 AND f.expiration_time<=now() AT TIME ZONE 'UTC' AND pr.pause_id=sqlc.arg(pause_id)::text::uuid AND pr.form_id=f.id::text AND pr.node_id=f.node_id;

-- name: GlobalFormStop :execrows
UPDATE workflow_runs r SET stop_requested_at=clock_timestamp(),status='scheduled',error=sqlc.arg(failure)::text
WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
 AND r.status='paused' AND r.stop_requested_at IS NULL;

-- name: FormMembers :many
SELECT a.id::text AS id,a.email FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='active'
 AND (sqlc.arg(everyone)::boolean OR a.id::text=ANY(sqlc.arg(members)::text[]))
ORDER BY a.id;

-- name: QueueFormMail :exec
INSERT INTO go_workflow_form_mail(recipient_id,run_id) VALUES(sqlc.arg(recipient)::text::uuid,sqlc.arg(run_id)::text::uuid);

-- name: LeaseFormMail :one
WITH next AS (
 SELECT m.recipient_id FROM go_workflow_form_mail m
 WHERE m.failed_at IS NULL AND m.available_at<=now()
 ORDER BY m.available_at,m.recipient_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE go_workflow_form_mail m SET available_at=clock_timestamp()+interval '1 minute',lease=sqlc.arg(lease)::text::uuid,attempt=m.attempt+1
FROM next n WHERE m.recipient_id=n.recipient_id RETURNING m.recipient_id::text AS recipient,m.run_id::text AS run_id;

-- name: ActiveFormMail :one
SELECT u.access_token,u.recipient_payload,d.channel_payload
FROM human_input_form_recipients u JOIN human_input_forms f ON f.id=u.form_id
JOIN human_input_form_deliveries d ON d.id=u.delivery_id AND d.form_id=f.id
JOIN workflow_runs r ON r.id=f.workflow_run_id AND r.tenant_id=f.tenant_id AND r.app_id=f.app_id
WHERE u.id=sqlc.arg(recipient)::text::uuid AND f.workflow_run_id=sqlc.arg(run_id)::text::uuid
 AND u.recipient_type IN ('email_member','email_external') AND d.delivery_method_type='email'
 AND r.status IN ('scheduled','running','paused') AND r.stop_requested_at IS NULL AND f.form_kind='runtime' AND f.status='waiting'
 AND f.expiration_time>now() AT TIME ZONE 'UTC'
 AND (sqlc.arg(global_secs)::bigint<=0 OR f.created_at+sqlc.arg(global_secs)::bigint*interval '1 second'>now() AT TIME ZONE 'UTC');

-- name: CompleteFormMail :execrows
DELETE FROM go_workflow_form_mail m WHERE m.recipient_id=sqlc.arg(recipient)::text::uuid AND m.lease=sqlc.arg(lease)::text::uuid;

-- name: RetryFormMail :execrows
UPDATE go_workflow_form_mail m SET lease=NULL,available_at=clock_timestamp()+m.attempt*interval '30 seconds',
 failed_at=CASE WHEN m.attempt>=5 THEN clock_timestamp() ELSE NULL END
WHERE m.recipient_id=sqlc.arg(recipient)::text::uuid AND m.lease=sqlc.arg(lease)::text::uuid;

-- name: RecordChatflowForm :execrows
INSERT INTO execution_extra_contents(id,type,workflow_run_id,message_id,form_id)
SELECT sqlc.arg(id)::text::uuid,'human_input',m.workflow_run_id,m.id,f.id
FROM messages m JOIN human_input_forms f ON f.app_id=m.app_id AND f.workflow_run_id=m.workflow_run_id
 AND f.conversation_id=m.conversation_id
WHERE m.id=sqlc.arg(message)::text::uuid AND f.id=sqlc.arg(form)::text::uuid
 AND f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.form_kind='runtime';

-- name: AddExternalWait :execrows
INSERT INTO workflow_pause_reasons(id,pause_id,type_,form_id,node_id,message)
SELECT sqlc.arg(id)::text::uuid,sqlc.arg(pause_id)::text::uuid,'external_wait',i.id::text,i.node_id,sqlc.arg(wait_type)::text
FROM external_agent_invocations i
WHERE i.id=sqlc.arg(wait_id)::text::uuid AND i.tenant_id=sqlc.arg(tenant)::text::uuid AND i.app_id=sqlc.arg(app)::text::uuid
 AND i.workflow_run_id=sqlc.arg(run_id)::text::uuid AND i.node_id=sqlc.arg(node)::text
 AND i.node_execution_id=sqlc.arg(execution)::text::uuid AND i.frame_id=sqlc.arg(frame)::text;

-- name: ReadExternalWait :one
SELECT i.node_execution_id::text AS execution,i.frame_id
FROM external_agent_invocations i
WHERE i.id=sqlc.arg(wait_id)::text::uuid AND i.tenant_id=sqlc.arg(tenant)::text::uuid AND i.app_id=sqlc.arg(app)::text::uuid
 AND i.workflow_run_id=sqlc.arg(run_id)::text::uuid AND i.node_id=sqlc.arg(node)::text;

-- name: NextExternalResult :one
-- A reply may arrive before the pause transaction commits. Claim by durable
-- state in either order, only for Go jobs and only after the latest attempt.
SELECT j.run_id::text AS run_id,j.pause_id::text AS pause_id
FROM go_workflow_jobs j
JOIN workflow_runs r ON r.id=j.run_id AND r.tenant_id=j.tenant_id AND r.app_id=j.app_id AND r.task_id=j.task_id
JOIN workflow_pauses p ON p.id=j.pause_id AND p.workflow_run_id=j.run_id AND p.workflow_id=r.workflow_id AND p.resumed_at IS NULL
JOIN workflow_pause_reasons pr ON pr.pause_id=p.id AND pr.type_='external_wait' AND pr.message=sqlc.arg(wait_type)::text
JOIN external_agent_invocations a ON a.tenant_id=j.tenant_id AND a.app_id=j.app_id AND a.workflow_run_id=j.run_id
 AND a.id::text=pr.form_id AND a.node_id=pr.node_id
JOIN LATERAL (
 SELECT i.local_state,i.deleted_at FROM external_agent_invocations i
 WHERE i.tenant_id=a.tenant_id AND i.execution_key=a.execution_key AND i.agent_id=a.agent_id
  AND i.app_id=a.app_id AND i.workflow_run_id=a.workflow_run_id AND i.node_execution_id=a.node_execution_id
 ORDER BY i.sequence DESC LIMIT 1
) latest ON true
WHERE j.state='paused' AND r.status='paused' AND r.stop_requested_at IS NULL
 AND (latest.local_state NOT IN ('waiting','retry_pending') OR latest.deleted_at IS NOT NULL)
ORDER BY p.created_at,j.run_id LIMIT 1 FOR UPDATE OF j,r SKIP LOCKED;
