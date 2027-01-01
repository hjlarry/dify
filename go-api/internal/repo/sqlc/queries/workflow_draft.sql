-- name: SaveDebugValues :execrows
INSERT INTO workflow_draft_variables(app_id,user_id,node_id,name,description,selector,value_type,value,visible,editable,node_execution_id,is_default_value)
SELECT a.id,sqlc.arg(actor)::text::uuid,x.node,x.name,x.description,json_build_array(x.node,x.name)::text,x.kind,x.body,x.visible,x.editable,
       nullif(x.execution,'')::uuid,x.initial
FROM apps a CROSS JOIN jsonb_to_recordset(sqlc.arg(items)::text::jsonb)
 AS x(node text,name text,description text,kind text,body text,visible boolean,editable boolean,execution text,initial boolean)
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
ORDER BY x.node,x.name
ON CONFLICT (app_id,user_id,node_id,name) DO UPDATE
SET created_at=excluded.created_at,updated_at=excluded.updated_at,last_edited_at=NULL,description=excluded.description,
    value_type=excluded.value_type,value=excluded.value,visible=excluded.visible,editable=excluded.editable,
    node_execution_id=excluded.node_execution_id,file_id=NULL,is_default_value=excluded.is_default_value
WHERE NOT excluded.is_default_value;

-- name: ReadDebugValues :many
SELECT v.id::text AS id,v.node_id,v.name,v.description,v.value_type,CASE WHEN sqlc.arg(summary)::boolean THEN '' ELSE v.value END::text AS body,v.visible,v.editable,v.is_default_value,
       coalesce(v.node_execution_id::text,'')::text AS execution,coalesce(f.upload_file_id::text,'')::text AS upload_id,
       coalesce(f.value_type,'')::text AS original_kind,v.created_at,v.updated_at,v.last_edited_at,(v.file_id IS NOT NULL)::boolean AS truncated,
       coalesce(f.size,0)::bigint AS original_size, coalesce(f.length,-1)::int AS original_length,
       count(*) OVER() AS total
FROM workflow_draft_variables v JOIN apps a ON a.id=v.app_id
LEFT JOIN workflow_draft_variable_files f ON f.id=v.file_id AND f.tenant_id=a.tenant_id AND f.app_id=a.id AND f.user_id=v.user_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND v.app_id=sqlc.arg(app)::text::uuid AND v.user_id=sqlc.arg(actor)::text::uuid
AND (sqlc.arg(summary)::boolean OR v.node_id=ANY(sqlc.arg(nodes)::text[]) OR v.id=nullif(sqlc.arg(id)::text,'')::uuid)
ORDER BY v.created_at DESC,v.id DESC
LIMIT nullif(sqlc.arg(page_size)::int,0) OFFSET sqlc.arg(skip_rows)::int;

-- name: BeginDebugStep :execrows
INSERT INTO workflow_node_executions
(id,tenant_id,app_id,workflow_id,triggered_from,"index",node_id,node_type,title,status,created_at,created_by_role,created_by,node_execution_id)
SELECT sqlc.arg(id)::text::uuid,w.tenant_id,w.app_id,w.id,'single-step',1,sqlc.arg(node)::text,sqlc.arg(node_type)::text,sqlc.arg(title)::text,
       'running',sqlc.arg(created)::timestamp,'account',sqlc.arg(actor)::text::uuid,sqlc.arg(id)::text
FROM workflows w
WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid AND w.id=sqlc.arg(workflow)::text::uuid
AND w.version='draft' AND w.graph=sqlc.arg(graph)::text AND w.environment_variables=sqlc.arg(environment)::text
AND w.conversation_variables=sqlc.arg(variables)::text AND w.features=sqlc.arg(features)::text;

-- name: EndDebugStep :execrows
UPDATE workflow_node_executions n SET inputs=nullif(sqlc.arg(inputs)::text,''),outputs=nullif(sqlc.arg(outputs)::text,''),
 process_data=nullif(sqlc.arg(process)::text,''),execution_metadata=nullif(sqlc.arg(metadata)::text,''),
 status=sqlc.arg(status)::text,error=nullif(sqlc.arg(failure)::text,''),
 elapsed_time=greatest(0,extract(epoch FROM (sqlc.arg(finished)::timestamp-n.created_at)))::float8,finished_at=sqlc.arg(finished)::timestamp
WHERE n.id=sqlc.arg(id)::text::uuid AND n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
AND n.workflow_id=sqlc.arg(workflow)::text::uuid AND n.created_by=sqlc.arg(actor)::text::uuid AND n.created_by_role='account'
AND n.workflow_run_id IS NULL AND n.triggered_from='single-step' AND n.status='running';

-- name: InsertDebugToolFile :execrows
INSERT INTO tool_files(id,user_id,tenant_id,file_key,mimetype,name,size)
SELECT sqlc.arg(file_id)::text::uuid,n.created_by,n.tenant_id,sqlc.arg(object_key),sqlc.arg(media),sqlc.arg(name),sqlc.arg(size)::integer
FROM workflow_node_executions n
WHERE n.id=sqlc.arg(id)::text::uuid AND n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
AND n.workflow_id=sqlc.arg(workflow)::text::uuid AND n.created_by=sqlc.arg(actor)::text::uuid AND n.created_by_role='account'
AND n.workflow_run_id IS NULL AND n.triggered_from='single-step' AND n.status='running';

-- name: NodeExecutionDetails :many
SELECT n.app_id::text AS source_app, coalesce(nullif(n.node_execution_id,''),n.id::text)::text AS execution,
 jsonb_build_object(
 'id',n.id,'index',n.index,'predecessor_node_id',n.predecessor_node_id,'node_id',n.node_id,'node_type',n.node_type,'title',n.title,
 'inputs',nullif(n.inputs,'')::jsonb,'outputs',nullif(n.outputs,'')::jsonb,'process_data',nullif(n.process_data,'')::jsonb,
 'status',n.status,'error',n.error,'elapsed_time',n.elapsed_time,'execution_metadata',coalesce(nullif(n.execution_metadata,'')::jsonb,'{}'::jsonb),
 'extras','{}'::jsonb,'created_at',floor(extract(epoch FROM n.created_at))::bigint,'finished_at',floor(extract(epoch FROM n.finished_at))::bigint,
 'created_by_role',n.created_by_role,
 'created_by_account',CASE WHEN u.id IS NOT NULL THEN jsonb_build_object('id',u.id,'name',u.name,'email',u.email) END,
 'created_by_end_user',CASE WHEN e.id IS NOT NULL THEN jsonb_build_object('id',e.id,'type',e.type,'is_anonymous',e.is_anonymous,'session_id',e.session_id) END,
 'inputs_truncated',coalesce('inputs'=ANY(files.kinds),false),'outputs_truncated',coalesce('outputs'=ANY(files.kinds),false),
 'process_data_truncated',coalesce('process_data'=ANY(files.kinds),false)
)::jsonb AS detail
FROM workflow_node_executions n
LEFT JOIN accounts u ON n.created_by_role='account' AND u.id=n.created_by
LEFT JOIN end_users e ON n.created_by_role IN ('end_user','end-user') AND e.id=n.created_by AND e.tenant_id=n.tenant_id AND e.app_id=n.app_id
LEFT JOIN LATERAL (SELECT array_agg(f.type::text) AS kinds FROM workflow_node_execution_offload f
  WHERE f.tenant_id=n.tenant_id AND f.app_id=n.app_id AND f.node_execution_id=n.id) files ON true
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid
AND CASE WHEN sqlc.arg(parent_id)::text<>'' THEN n.workflow_run_id=nullif(sqlc.arg(run_id)::text,'')::uuid AND n.triggered_from='workflow-tool'
 AND EXISTS (SELECT 1 FROM workflow_node_executions p
    WHERE p.tenant_id=n.tenant_id AND p.workflow_run_id=n.workflow_run_id AND p.node_type='tool'
    AND (p.id::text=sqlc.arg(parent_id)::text OR p.node_execution_id=sqlc.arg(parent_id)::text)
    AND n.triggered_from_workflow_id=p.workflow_id AND n.triggered_from_node_execution_id=coalesce(nullif(p.node_execution_id,''),p.id::text))
 WHEN sqlc.arg(run_id)::text<>'' THEN n.app_id=sqlc.arg(app)::text::uuid AND n.triggered_from<>'workflow-tool'
     AND n.workflow_run_id=nullif(sqlc.arg(run_id)::text,'')::uuid
 ELSE n.app_id=sqlc.arg(app)::text::uuid AND n.triggered_from<>'workflow-tool'
     AND n.workflow_id=nullif(sqlc.arg(workflow)::text,'')::uuid AND n.node_id=sqlc.arg(node)::text
     AND (n.status<>'paused' OR (n.node_type='agent' AND nullif(n.execution_metadata,'')::jsonb#>'{agent_log,external_wait}'='true'::jsonb))
     AND (sqlc.arg(id)::text='' OR n.id=nullif(sqlc.arg(id)::text,'')::uuid) END
ORDER BY CASE WHEN sqlc.arg(run_id)::text='' THEN n.created_at END DESC,n.created_at,n.index,n.id DESC
LIMIT CASE WHEN sqlc.arg(run_id)::text='' THEN 1 END;

-- name: FindDebugConversation :one
SELECT c.id::text AS id FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.from_account_id=sqlc.arg(actor)::text::uuid
 AND c.from_source='console' AND c.invoke_from='debugger' AND c.status='normal' AND NOT c.is_deleted
 AND (c.id::text=sqlc.arg(preferred)::text OR c.name='Draft Debugging Conversation')
ORDER BY (c.id::text=sqlc.arg(preferred)::text) DESC,c.created_at DESC LIMIT 1;

-- name: CreateDebugConversation :one
INSERT INTO conversations(app_id,app_model_config_id,model_id,mode,name,inputs,introduction,system_instruction,status,invoke_from,from_source,from_account_id)
SELECT a.id,a.app_model_config_id,'',a.mode,'Draft Debugging Conversation','{}','','','normal','debugger','console',sqlc.arg(actor)::text::uuid
FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.mode='advanced-chat'
RETURNING id::text AS id;

-- name: LockDebugUploads :many
SELECT u.id::text AS id FROM upload_files u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid
AND u.id=ANY(sqlc.arg(files)::text[]::uuid[]) ORDER BY u.id FOR SHARE;

-- name: EditDebugValue :execrows
UPDATE workflow_draft_variables v SET updated_at=clock_timestamp(),
 last_edited_at=CASE WHEN sqlc.arg(reset_)::boolean THEN NULL ELSE clock_timestamp() END,
 name=sqlc.arg(name)::text,selector=json_build_array(v.node_id,sqlc.arg(name)::text)::text,
 value_type=sqlc.arg(kind)::text,value=sqlc.arg(body)::text,
 file_id=CASE WHEN sqlc.arg(replace_value)::boolean THEN NULL ELSE v.file_id END
FROM apps a WHERE v.app_id=a.id AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
AND v.user_id=sqlc.arg(actor)::text::uuid AND v.id=sqlc.arg(id)::text::uuid AND v.editable
AND v.updated_at=sqlc.arg(updated)::timestamp AND v.value_type=sqlc.arg(previous)::text
AND (sqlc.arg(workflow)::text='' OR EXISTS (SELECT 1 FROM workflows w WHERE w.id=nullif(sqlc.arg(workflow)::text,'')::uuid
 AND w.app_id=a.id AND w.tenant_id=a.tenant_id AND w.version='draft' AND w.graph=sqlc.arg(graph)::text AND w.conversation_variables=sqlc.arg(variables)::text));

-- name: DeleteDebugValues :execrows
DELETE FROM workflow_draft_variables v USING apps a WHERE v.app_id=a.id AND a.tenant_id=sqlc.arg(tenant)::text::uuid
AND a.id=sqlc.arg(app)::text::uuid AND v.user_id=sqlc.arg(actor)::text::uuid
AND (sqlc.arg(id)::text='' OR v.id=nullif(sqlc.arg(id)::text,'')::uuid)
AND (sqlc.arg(node)::text='' OR v.node_id=sqlc.arg(node)::text)
AND (sqlc.narg(updated)::timestamp IS NULL OR v.updated_at=sqlc.narg(updated)::timestamp);

-- name: OriginalDebugValue :one
SELECT coalesce((nullif(n.outputs,'')::jsonb->(sqlc.arg(output_name)::text))::text,
 CASE WHEN sqlc.arg(system_)::boolean THEN (nullif(r.inputs,'')::jsonb->(sqlc.arg(output_name)::text))::text END,'')::text AS original,
 coalesce(f.file_id::text,'')::text AS upload_id
FROM workflow_node_executions n
LEFT JOIN workflow_runs r ON n.workflow_run_id=r.id AND n.tenant_id=r.tenant_id AND n.app_id=r.app_id
LEFT JOIN workflow_node_execution_offload f ON f.node_execution_id=n.id AND f.app_id=n.app_id AND f.tenant_id=n.tenant_id AND f.type='outputs'
WHERE n.id=sqlc.arg(execution)::text::uuid AND n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
AND n.created_by=sqlc.arg(actor)::text::uuid AND n.created_by_role='account';

-- name: FinishExternalDebug :one
-- Only the invocation attached by the Go debug host may close this wait.
-- Older executions retain their result but cannot replace newer debug inputs.
UPDATE workflow_node_executions n SET inputs=sqlc.arg(inputs)::text,outputs=sqlc.arg(outputs)::text,
 execution_metadata=sqlc.arg(metadata)::text,status=sqlc.arg(status)::text,error=nullif(sqlc.arg(failure)::text,''),
 elapsed_time=greatest(0,extract(epoch FROM (sqlc.arg(finished)::timestamp-n.created_at)))::float8,finished_at=sqlc.arg(finished)::timestamp
WHERE n.id=sqlc.arg(id)::text::uuid AND n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
 AND n.workflow_id=sqlc.arg(workflow)::text::uuid AND n.created_by=sqlc.arg(actor)::text::uuid AND n.created_by_role='account'
 AND n.workflow_run_id IS NULL AND n.triggered_from='single-step' AND n.status='paused' AND n.node_id=sqlc.arg(node)::text
 AND n.execution_metadata::jsonb#>>'{agent_log,invocation_id}'=sqlc.arg(anchor)::text
RETURNING NOT EXISTS (SELECT 1 FROM workflow_node_executions other WHERE other.tenant_id=n.tenant_id AND other.app_id=n.app_id
 AND other.workflow_id=n.workflow_id AND other.node_id=n.node_id AND (other.created_at,other.id)>(n.created_at,n.id)) AS latest;
