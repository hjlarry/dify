-- name: ExecutionDefinition :one
SELECT w.id::text AS id,w.tenant_id::text AS tenant,w.app_id::text AS app,a.mode,w.type,w.version,
       coalesce(w.kind,'')::text AS kind,w.graph,w.features,w.environment_variables,w.conversation_variables
FROM workflows w JOIN apps a ON a.tenant_id=w.tenant_id AND w.app_id=a.id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.status='normal'
AND a.mode IN ('workflow','advanced-chat') AND coalesce(w.kind,'standard') IN ('','standard')
AND CASE WHEN sqlc.arg(draft)::boolean THEN w.version='draft' AND sqlc.arg(actor_role)::text='account'
        ELSE w.version<>'draft' AND w.id=coalesce(nullif(sqlc.arg(workflow)::text,'')::uuid,a.workflow_id) END
AND ((sqlc.arg(actor_role)::text='account' AND EXISTS (
        SELECT 1 FROM tenant_account_joins j JOIN accounts u ON j.account_id=u.id AND u.status='active'
        WHERE j.tenant_id=a.tenant_id AND j.account_id=sqlc.arg(actor)::text::uuid))
  OR (sqlc.arg(actor_role)::text='end-user' AND EXISTS (
        SELECT 1 FROM end_users e WHERE e.tenant_id=a.tenant_id AND e.app_id=a.id AND e.id=sqlc.arg(actor)::text::uuid)))
ORDER BY w.updated_at DESC,w.id DESC LIMIT 1;

-- name: LockExecutionApp :one
SELECT coalesce(a.max_active_requests,0)::int AS concurrency FROM apps a
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.status='normal'
AND (sqlc.arg(conversation)::text='' OR EXISTS (
    SELECT 1 FROM conversations c WHERE c.id=nullif(sqlc.arg(conversation)::text,'')::uuid
    AND c.app_id=a.id AND NOT c.is_deleted AND c.status='normal'
    AND ((sqlc.arg(actor_role)::text='account' AND c.from_account_id=sqlc.arg(actor)::text::uuid)
         OR (sqlc.arg(actor_role)::text='end-user' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid))))
FOR UPDATE;

-- name: ActiveExecutions :one
SELECT count(*) FROM go_workflow_jobs j WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid
AND j.app_id=sqlc.arg(app)::text::uuid AND j.state IN ('ready','running');

-- name: CreateScheduledRun :execrows
INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,graph,inputs,status,created_by_role,created_by,task_id,created_at,connection_context)
SELECT sqlc.arg(run_id)::text::uuid,w.tenant_id,w.app_id,w.id,w.type,sqlc.arg(origin),w.version,w.graph,sqlc.arg(inputs)::text,'scheduled',
       sqlc.arg(actor_role),sqlc.arg(actor)::text::uuid,sqlc.arg(task)::text::uuid,statement_timestamp(),sqlc.narg(connection_context)::text
FROM workflows w WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid AND w.id=sqlc.arg(workflow)::text::uuid
 AND w.version=sqlc.arg(pinned_version) AND w.graph=sqlc.arg(graph) AND w.features=sqlc.arg(features)
 AND w.environment_variables=sqlc.arg(env) AND w.conversation_variables=sqlc.arg(variables)
ON CONFLICT (id) DO NOTHING;

-- name: ScheduleExecution :execrows
INSERT INTO go_workflow_jobs(tenant_id,app_id,run_id,task_id,payload,state,available_at)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(run_id)::text::uuid,sqlc.arg(task)::text::uuid,sqlc.arg(payload),'ready',
       CASE WHEN sqlc.arg(reserved)::boolean THEN clock_timestamp()+interval '10 seconds' ELSE clock_timestamp() END)
ON CONFLICT DO NOTHING;

-- name: ClaimExecution :one
WITH picked AS (
    SELECT j.run_id FROM go_workflow_jobs j WHERE j.state IN ('ready','running')
    AND j.available_at<=clock_timestamp() AND (sqlc.arg(run_id)::text='' OR j.run_id=nullif(sqlc.arg(run_id)::text,'')::uuid)
    ORDER BY j.available_at,j.run_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE go_workflow_jobs j SET lease=sqlc.arg(lease)::text::uuid,attempt=j.attempt+1,state='running',
 available_at=clock_timestamp()+sqlc.arg(ttl_ms)::bigint*interval '1 millisecond'
FROM picked p WHERE p.run_id=j.run_id
RETURNING j.run_id::text AS id,j.tenant_id::text AS tenant,j.app_id::text AS app,j.task_id::text AS task,
 j.payload,j.checkpoint,j.effect_pending,j.attempt,(j.admitted_at IS NOT NULL)::boolean AS admitted,coalesce(j.pause_id::text,'')::text AS pause_id;

-- name: StartExecution :one
UPDATE workflow_runs r SET status='running' WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant)::text::uuid
AND r.app_id=sqlc.arg(app)::text::uuid AND r.task_id=sqlc.arg(task)::text::uuid AND r.workflow_id=sqlc.arg(workflow)::text::uuid
AND r.created_by=sqlc.arg(actor)::text::uuid AND replace(r.created_by_role,'_','-')=sqlc.arg(actor_role)::text
AND r.version=sqlc.arg(pinned_version) AND r.status IN ('scheduled','running')
RETURNING coalesce(r.graph,'')::text AS graph,(r.stop_requested_at IS NOT NULL)::boolean AS stopping,
 coalesce(r.error,'')::text AS failure,coalesce(r.total_steps,0)::int AS total_steps,r.total_tokens,r.elapsed_time,coalesce(r.exceptions_count,0)::int AS exceptions_count;

-- name: RenewExecution :one
UPDATE go_workflow_jobs j SET available_at=clock_timestamp()+sqlc.arg(ttl_ms)::bigint*interval '1 millisecond'
FROM workflow_runs r WHERE j.run_id=sqlc.arg(run_id)::text::uuid AND j.tenant_id=sqlc.arg(tenant)::text::uuid
 AND j.app_id=sqlc.arg(app)::text::uuid AND j.lease=sqlc.arg(lease)::text::uuid AND j.available_at>clock_timestamp()
 AND j.state='running' AND r.id=j.run_id AND r.tenant_id=j.tenant_id AND r.app_id=j.app_id AND r.status='running'
RETURNING (r.stop_requested_at IS NOT NULL)::boolean AS stopping;

-- name: OwnedExecution :one
SELECT r.id::text AS id,r.workflow_id::text AS workflow,r.type,r.version,a.mode,r.triggered_from,r.status,r.created_at,r.finished_at,r.elapsed_time,
 coalesce(r.total_steps,0)::int AS steps,r.total_tokens,coalesce(r.exceptions_count,0)::int AS exceptions,coalesce(r.task_id::text,'')::text AS task,
 coalesce(r.inputs,'{}')::text AS inputs,coalesce(r.outputs,'null')::text AS outputs,coalesce(r.error,'')::text AS failure,
 (r.stop_requested_at IS NOT NULL)::boolean AS stopping,
 coalesce((SELECT m.conversation_id::text FROM messages m WHERE m.app_id=a.id AND m.workflow_run_id=r.id ORDER BY m.created_at,m.id LIMIT 1),'')::text AS conversation
FROM workflow_runs r JOIN apps a ON a.tenant_id=r.tenant_id AND a.id=r.app_id
WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
AND replace(r.created_by_role,'_','-')=sqlc.arg(actor_role)::text AND r.created_by=sqlc.arg(actor)::text::uuid;

-- name: LockOwnedTask :one
SELECT j.run_id::text AS id,j.state,coalesce(j.pause_id::text,'')::text AS pause_id FROM go_workflow_jobs j JOIN workflow_runs r ON r.tenant_id=j.tenant_id
AND r.id=j.run_id AND r.app_id=j.app_id AND r.task_id=j.task_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid AND j.task_id=sqlc.arg(task)::text::uuid
AND ((sqlc.arg(app_editor)::boolean AND sqlc.arg(actor_role)::text='account') OR
     (replace(r.created_by_role,'_','-')=sqlc.arg(actor_role)::text AND r.created_by=sqlc.arg(actor)::text::uuid))
FOR UPDATE OF j,r;

-- name: SignalExecutionStop :execrows
UPDATE workflow_runs r SET stop_requested_at=coalesce(stop_requested_at,clock_timestamp()),
 agent_calls_closed_at=coalesce(agent_calls_closed_at,timezone('UTC',clock_timestamp())),
 status=CASE WHEN status='paused' THEN 'scheduled' ELSE status END
WHERE r.id=sqlc.arg(run_id)::text::uuid AND r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
AND r.status IN ('scheduled','running','paused');

-- name: WakeStoppedExecution :exec
UPDATE go_workflow_jobs j SET state='ready',available_at=clock_timestamp()
WHERE j.run_id=sqlc.arg(run_id)::text::uuid AND j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid
AND j.state='paused';

-- name: CheckScheduledExecution :one
SELECT j.payload,r.graph FROM go_workflow_jobs j JOIN workflow_runs r ON j.run_id=r.id AND j.app_id=r.app_id AND j.tenant_id=r.tenant_id
WHERE j.run_id=sqlc.arg(run_id)::text::uuid AND j.tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: ConfirmWorkflowCharge :execrows
UPDATE go_workflow_jobs j SET admitted_at=coalesce(j.admitted_at,clock_timestamp()),
 available_at=CASE WHEN j.state='ready' AND j.admitted_at IS NULL THEN clock_timestamp() ELSE j.available_at END
WHERE j.run_id=sqlc.arg(run_id)::text::uuid AND j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid
 AND j.task_id=sqlc.arg(task)::text::uuid AND j.payload=sqlc.arg(payload);

-- name: InsertWorkflowToolFile :execrows
INSERT INTO tool_files(id,user_id,tenant_id,conversation_id,file_key,mimetype,name,size)
SELECT sqlc.arg(file_id)::text::uuid,sqlc.arg(actor)::text::uuid,sqlc.arg(tenant)::text::uuid,
 nullif(sqlc.arg(conversation)::text,'')::uuid,sqlc.arg(object_key),sqlc.arg(media),sqlc.arg(name),sqlc.arg(size)::integer
FROM go_workflow_jobs j JOIN workflow_runs r ON r.id=j.run_id AND r.app_id=j.app_id AND r.tenant_id=j.tenant_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid
AND j.run_id=sqlc.arg(run_id)::text::uuid AND j.lease=sqlc.arg(lease)::text::uuid AND j.state='running'
AND j.available_at>clock_timestamp() AND r.created_by=sqlc.arg(actor)::text::uuid AND r.status='running' AND r.stop_requested_at IS NULL;

-- name: DraftBuilder :one
SELECT coalesce(a.created_by::text,'')::text AS creator, j.role
FROM apps a JOIN tenant_account_joins j ON j.tenant_id=a.tenant_id
JOIN accounts u ON u.id=j.account_id AND u.status='active'
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
  AND u.id=sqlc.arg(actor)::text::uuid AND a.status='normal';

-- name: LockRunGuestChoice :one
SELECT c.id::text AS id FROM end_user_connections c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.account_id IS NULL
 AND c.end_user_id=sqlc.arg(visitor)::text::uuid AND c.id=sqlc.arg(connection)::text::uuid
 AND c.status='connected' AND c.provider=sqlc.arg(provider)
FOR SHARE;

-- name: ReadRunGuestContext :one
SELECT r.connection_context FROM workflow_runs r
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
 AND r.id=sqlc.arg(run_id)::text::uuid AND r.workflow_id=sqlc.arg(workflow)::text::uuid
 AND r.created_by=sqlc.arg(visitor)::text::uuid AND replace(r.created_by_role,'_','-')='end-user'
 AND r.version<>'draft';
