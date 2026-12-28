-- name: ConsoleRunCursor :one
SELECT r.created_at FROM workflow_runs r
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.id=sqlc.arg(last_id)::text::uuid
AND r.triggered_from=sqlc.arg(origin)::text AND (sqlc.arg(status_)::text='' OR r.status=sqlc.arg(status_)::text);

-- name: ConsoleRunPage :many
SELECT (jsonb_build_object('id',r.id,'version',r.version,'status',r.status,'elapsed_time',r.elapsed_time,'total_tokens',r.total_tokens,
 'total_steps',r.total_steps,'created_at',floor(extract(epoch FROM r.created_at))::bigint,'finished_at',floor(extract(epoch FROM r.finished_at))::bigint,
 'exceptions_count',r.exceptions_count,'retry_index',NULL,
 'created_by_account',CASE WHEN u.id IS NOT NULL THEN jsonb_build_object('id',u.id,'name',u.name,'email',u.email) END)
 || CASE WHEN sqlc.arg(chat)::boolean THEN jsonb_build_object('conversation_id',m.conversation_id,'message_id',m.id) ELSE '{}'::jsonb END)::jsonb AS detail
FROM workflow_runs r
LEFT JOIN accounts u ON r.created_by_role='account' AND u.id=r.created_by
LEFT JOIN LATERAL(SELECT msg.id,msg.conversation_id FROM messages msg WHERE sqlc.arg(chat)::boolean
  AND msg.workflow_run_id=r.id AND msg.app_id=r.app_id ORDER BY msg.created_at DESC LIMIT 1) m ON true
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.triggered_from=sqlc.arg(origin)::text
AND (sqlc.arg(status_)::text='' OR r.status=sqlc.arg(status_)::text)
AND (sqlc.narg(before_)::timestamp IS NULL OR (r.created_at,r.id)<(sqlc.narg(before_)::timestamp,nullif(sqlc.arg(last_id)::text,'')::uuid))
ORDER BY r.created_at DESC,r.id DESC LIMIT sqlc.arg(page_size)::int;

-- name: ConsoleRunCounts :many
SELECT r.status,count(*) AS quantity FROM workflow_runs r
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.triggered_from=sqlc.arg(origin)::text
AND (sqlc.arg(status_)::text='' OR r.status=sqlc.arg(status_)::text)
AND (sqlc.narg(after_)::timestamp IS NULL OR r.created_at>=sqlc.narg(after_)::timestamp)
GROUP BY r.status;

-- name: ConsoleRunDetail :one
SELECT jsonb_build_object('id',r.id,'version',r.version,'status',r.status,'elapsed_time',r.elapsed_time,'total_tokens',r.total_tokens,
 'total_steps',r.total_steps,'created_at',floor(extract(epoch FROM r.created_at))::bigint,'finished_at',floor(extract(epoch FROM r.finished_at))::bigint,
 'exceptions_count',r.exceptions_count,'graph',coalesce(nullif(r.graph,'')::jsonb,'{}'::jsonb),
 'inputs',coalesce(nullif(r.inputs,'')::jsonb,'{}'::jsonb),'outputs',coalesce(nullif(r.outputs,'')::jsonb,'{}'::jsonb),
 'error',r.error,'created_by_role',r.created_by_role,
 'created_by_account',CASE WHEN u.id IS NOT NULL THEN jsonb_build_object('id',u.id,'name',u.name,'email',u.email) END,
 'created_by_end_user',CASE WHEN e.id IS NOT NULL THEN jsonb_build_object('id',e.id,'type',e.type,'session_id',e.session_id,'is_anonymous',e.is_anonymous) END)::jsonb AS detail
FROM workflow_runs r
LEFT JOIN accounts u ON r.created_by_role='account' AND u.id=r.created_by
LEFT JOIN end_users e ON r.created_by_role IN ('end_user','end-user') AND e.id=r.created_by AND e.app_id=r.app_id AND e.tenant_id=r.tenant_id
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.id=sqlc.arg(run_id)::text::uuid;

-- name: ConsoleRunPauses :many
SELECT p.created_at AS paused_at,coalesce(f.id::text,'')::text AS form_id,coalesce(f.node_id,'')::text AS node,
       coalesce(f.form_definition::jsonb->>'node_title','')::text AS title,coalesce(recipient.access_token,'')::text AS token
FROM workflow_runs r
LEFT JOIN workflow_pauses p ON p.workflow_run_id=r.id AND p.workflow_id=r.workflow_id AND r.status='paused' AND p.resumed_at IS NULL
LEFT JOIN workflow_pause_reasons reason ON reason.pause_id=p.id AND reason.type_ IN ('hitl_required','human_input_required')
LEFT JOIN human_input_forms f ON f.id::text=reason.form_id AND f.workflow_run_id=r.id AND f.tenant_id=r.tenant_id
    AND f.app_id=r.app_id AND f.form_kind='runtime' AND f.node_id=reason.node_id AND f.status='waiting'
LEFT JOIN LATERAL(SELECT u.access_token FROM human_input_form_recipients u WHERE u.form_id=f.id AND u.recipient_type IN ('backstage','console')
    ORDER BY (u.recipient_type='backstage') DESC,u.created_at,u.id LIMIT 1) recipient ON true
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.id=sqlc.arg(run_id)::text::uuid
ORDER BY reason.created_at,reason.id;
