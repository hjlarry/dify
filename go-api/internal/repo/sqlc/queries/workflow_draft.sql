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
SELECT v.id::text AS id,v.node_id,v.name,v.description,v.value_type,v.value,v.visible,v.editable,v.is_default_value,
       coalesce(v.node_execution_id::text,'')::text AS execution,coalesce(f.upload_file_id::text,'')::text AS upload_id,
       coalesce(f.value_type,'')::text AS original_kind,v.created_at,v.updated_at,v.last_edited_at
FROM workflow_draft_variables v JOIN apps a ON a.id=v.app_id
LEFT JOIN workflow_draft_variable_files f ON f.id=v.file_id AND f.tenant_id=a.tenant_id AND f.app_id=a.id AND f.user_id=v.user_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND v.app_id=sqlc.arg(app)::text::uuid AND v.user_id=sqlc.arg(actor)::text::uuid
AND v.node_id=ANY(sqlc.arg(nodes)::text[])
ORDER BY v.created_at DESC,v.id DESC;
