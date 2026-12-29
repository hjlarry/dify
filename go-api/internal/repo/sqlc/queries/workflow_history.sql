-- name: LockRunningExecution :one
SELECT j.event_seq,(r.stop_requested_at IS NOT NULL)::boolean AS stopping
FROM go_workflow_jobs j JOIN workflow_runs r ON r.id=j.run_id AND r.tenant_id=j.tenant_id AND r.app_id=j.app_id AND r.task_id=j.task_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid
AND j.run_id=sqlc.arg(run_id)::text::uuid AND j.lease=sqlc.arg(lease)::text::uuid AND j.state='running' AND j.available_at>clock_timestamp()
AND r.workflow_id=sqlc.arg(workflow)::text::uuid AND r.created_by=sqlc.arg(actor)::text::uuid
AND replace(r.created_by_role,'_','-')=sqlc.arg(actor_role)::text AND r.status='running'
FOR UPDATE OF j,r;

-- name: RecordWorkflowAppLog :exec
INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
SELECT r.tenant_id,r.app_id,r.workflow_id,r.id,sqlc.arg(origin),r.created_by_role,r.created_by
FROM workflow_runs r WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.id=sqlc.arg(run_id)::text::uuid
AND NOT EXISTS (SELECT 1 FROM workflow_app_logs l WHERE l.tenant_id=r.tenant_id AND l.app_id=r.app_id AND l.workflow_run_id=r.id);

-- name: RecordWorkflowEvent :exec
INSERT INTO go_workflow_events(tenant_id,app_id,run_id,seq,kind,body)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(run_id)::text::uuid,sqlc.arg(seq),sqlc.arg(kind),sqlc.arg(body));

-- name: AdvanceWorkflowJob :execrows
UPDATE go_workflow_jobs j SET event_seq=sqlc.arg(seq),effect_pending=CASE WHEN sqlc.arg(saved)::boolean THEN false ELSE (j.effect_pending OR sqlc.arg(effect)::boolean) END,
 checkpoint=CASE WHEN sqlc.arg(saved)::boolean THEN sqlc.arg(checkpoint)::bytea ELSE j.checkpoint END
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid AND j.run_id=sqlc.arg(run_id)::text::uuid
 AND j.lease=sqlc.arg(lease)::text::uuid AND j.state='running' AND j.available_at>clock_timestamp();

-- name: ReadWorkflowEvents :many
SELECT e.seq,e.kind,e.body FROM go_workflow_events e JOIN workflow_runs r ON r.id=e.run_id AND r.app_id=e.app_id AND r.tenant_id=e.tenant_id
WHERE e.tenant_id=sqlc.arg(tenant)::text::uuid AND e.app_id=sqlc.arg(app)::text::uuid AND e.run_id=sqlc.arg(run_id)::text::uuid
AND r.created_by=sqlc.arg(actor)::text::uuid AND replace(r.created_by_role,'_','-')=sqlc.arg(actor_role)::text AND e.seq>sqlc.arg(after_seq)
ORDER BY e.seq LIMIT sqlc.arg(page_size);


-- name: BeginNodeExecution :execrows
INSERT INTO workflow_node_executions AS n
(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,"index",predecessor_node_id,node_id,node_type,title,
status,created_at,created_by_role,created_by,node_execution_id,triggered_from_workflow_id,triggered_from_node_execution_id)
SELECT sqlc.arg(id)::text::uuid,r.tenant_id,sqlc.arg(node_app)::text::uuid,sqlc.arg(node_workflow)::text::uuid,r.id,
sqlc.arg(triggered),sqlc.arg(ordinal)::int,nullif(sqlc.arg(predecessor)::text,''),sqlc.arg(node),sqlc.arg(node_type),sqlc.arg(title),
'running',sqlc.arg(created)::timestamp,r.created_by_role,r.created_by,sqlc.arg(execution)::text,nullif(sqlc.arg(parent_workflow)::text,'')::uuid,nullif(sqlc.arg(parent_execution)::text,'')
FROM workflow_runs r WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant)::text::uuid
AND r.app_id=sqlc.arg(app)::text::uuid AND
((r.app_id=sqlc.arg(node_app)::text::uuid AND r.workflow_id=sqlc.arg(node_workflow)::text::uuid)
 OR EXISTS (SELECT 1 FROM workflows w WHERE w.id=sqlc.arg(node_workflow)::text::uuid AND w.tenant_id=r.tenant_id
            AND w.app_id=sqlc.arg(node_app)::text::uuid AND w.version<>'draft'))
ON CONFLICT (id) DO UPDATE SET status='running',finished_at=NULL
WHERE n.tenant_id=excluded.tenant_id AND n.app_id=excluded.app_id AND n.workflow_id=excluded.workflow_id
 AND n.workflow_run_id=excluded.workflow_run_id AND n.node_id=excluded.node_id AND n.node_type=excluded.node_type
 AND n.status='paused' AND n.created_by=excluded.created_by AND n.node_execution_id=excluded.node_execution_id;

-- name: FinishNodeExecution :execrows
UPDATE workflow_node_executions n SET
 inputs=nullif(sqlc.arg(inputs)::text,''),outputs=nullif(sqlc.arg(outputs)::text,''),
 process_data=CASE WHEN n.agent_workspace_binding_id IS NULL THEN nullif(sqlc.arg(process)::text,'')
    ELSE (coalesce(nullif(sqlc.arg(process)::text,'')::jsonb,'{}'::jsonb) || coalesce(n.process_data::jsonb,'{}'::jsonb))::text END,
 execution_metadata=nullif(sqlc.arg(metadata)::text,''),status=sqlc.arg(status)::text,error=nullif(sqlc.arg(failure)::text,''),
 elapsed_time=greatest(0,extract(epoch FROM (sqlc.arg(finished)::timestamp-n.created_at)))::float8,
 finished_at=CASE WHEN sqlc.arg(status)::text='paused' THEN NULL ELSE sqlc.arg(finished)::timestamp END
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid AND n.workflow_id=sqlc.arg(workflow)::text::uuid
AND n.workflow_run_id=sqlc.arg(run_id)::text::uuid AND n.node_execution_id=sqlc.arg(execution)::text
AND n.node_id=sqlc.arg(node)::text AND n.status='running';

-- name: SaveConversationValue :execrows
INSERT INTO workflow_conversation_variables AS v(id,conversation_id,app_id,data)
SELECT sqlc.arg(variable)::text::uuid,c.id,c.app_id,sqlc.arg(data_)::text
FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='account' AND c.from_account_id=sqlc.arg(actor)::text::uuid)
  OR (sqlc.arg(actor_role)::text='end-user' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid))
ON CONFLICT(id,conversation_id) DO UPDATE SET data=excluded.data,updated_at=clock_timestamp()
WHERE v.app_id=excluded.app_id;

-- name: EndActiveNodes :exec
UPDATE workflow_node_executions n SET status=sqlc.arg(status),finished_at=sqlc.arg(finished)::timestamp,
 elapsed_time=greatest(0,extract(epoch FROM (sqlc.arg(finished)::timestamp-n.created_at)))::float8,error=nullif(sqlc.arg(failure)::text,'')
WHERE n.workflow_run_id=sqlc.arg(run_id)::text::uuid AND n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.status IN ('running','paused','pending');

-- name: EndExecution :execrows
UPDATE workflow_runs r SET agent_calls_closed_at=CASE WHEN sqlc.arg(status)::text='paused' THEN agent_calls_closed_at
 ELSE coalesce(agent_calls_closed_at,timezone('UTC',clock_timestamp())) END,
 status=sqlc.arg(status)::text,outputs=nullif(sqlc.arg(outputs)::text,''),error=nullif(sqlc.arg(failure)::text,''),
 elapsed_time=sqlc.arg(elapsed)::float8,total_tokens=sqlc.arg(tokens)::int,total_steps=sqlc.arg(steps)::int,exceptions_count=sqlc.arg(exceptions)::int,
 finished_at=CASE WHEN sqlc.arg(status)::text='paused' THEN NULL ELSE sqlc.arg(finished)::timestamp END
WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
AND r.status='running' AND (r.stop_requested_at IS NULL OR sqlc.arg(status)::text='stopped');

-- name: CloseExecutionJob :execrows
UPDATE go_workflow_jobs j SET state=sqlc.arg(state),event_seq=sqlc.arg(seq),effect_pending=false,checkpoint=NULL,lease=NULL,
 pause_id=nullif(sqlc.arg(pause_id)::text,'')::uuid
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid AND j.run_id=sqlc.arg(run_id)::text::uuid
AND j.lease=sqlc.arg(lease)::text::uuid AND j.state='running' AND j.available_at>clock_timestamp();

-- name: ExecutionPosition :one
SELECT r.created_at,CASE WHEN r.created_by_role='account'
 THEN jsonb_build_object('id',u.id,'name',u.name,'email',u.email)
 ELSE jsonb_build_object('id',e.id,'user',e.session_id) END::jsonb AS creator,
 coalesce((SELECT max(n.index) FROM workflow_node_executions n WHERE n.tenant_id=r.tenant_id AND n.workflow_run_id=r.id
   AND n.triggered_from IN ('workflow-run','single-step')),0)::integer AS ordinal
FROM workflow_runs r JOIN apps a ON a.tenant_id=r.tenant_id AND a.id=r.app_id AND a.status='normal'
LEFT JOIN accounts u ON u.id=r.created_by AND r.created_by_role='account' AND u.status='active'
LEFT JOIN end_users e ON e.id=r.created_by AND e.tenant_id=r.tenant_id AND e.app_id=r.app_id AND r.created_by_role IN ('end-user','end_user')
WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
AND r.created_by=sqlc.arg(actor)::text::uuid AND replace(r.created_by_role,'_','-')=sqlc.arg(actor_role)::text
AND (e.id IS NOT NULL OR EXISTS (SELECT 1 FROM tenant_account_joins j WHERE j.account_id=u.id AND j.tenant_id=r.tenant_id));

-- name: OpenNodeExecutions :many
SELECT n.id::text AS id,coalesce(n.node_execution_id,n.id::text)::text AS execution,n.node_id,n.title,n.node_type,n.status,
 n.index,n.created_at,n.workflow_id::text AS workflow,n.app_id::text AS node_app,n.triggered_from,coalesce(n.predecessor_node_id,'')::text AS previous
FROM workflow_node_executions n JOIN workflow_runs r ON n.tenant_id=r.tenant_id AND n.workflow_run_id=r.id
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.id=sqlc.arg(run_id)::text::uuid
AND n.status IN ('paused','running') ORDER BY n.index,n.id;

-- name: LockRunConversation :one
SELECT c.id::text AS id FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND c.status='normal'
 AND ((sqlc.arg(actor_role)::text='account' AND c.from_account_id=sqlc.arg(actor)::text::uuid)
  OR (sqlc.arg(actor_role)::text='end-user' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid))
FOR UPDATE OF c;

-- name: AddRunConversationDefault :exec
INSERT INTO workflow_conversation_variables(id,conversation_id,app_id,data)
VALUES(sqlc.arg(variable)::text::uuid,sqlc.arg(conversation)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(data_)::text)
ON CONFLICT(id,conversation_id) DO NOTHING;

-- name: RunConversationValues :many
SELECT id::text AS id,data FROM workflow_conversation_variables WHERE conversation_id=sqlc.arg(conversation)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
ORDER BY created_at,id;
