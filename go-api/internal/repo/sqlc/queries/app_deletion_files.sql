-- The source rows are the durable object manifest. Never delete cross-app
-- references, or delete database evidence before object storage acknowledges.
-- name: AppDeletionObjects :many
WITH owner AS (
 SELECT d.tenant_id,d.app_id FROM go_app_deletions d
 WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.app_id=sqlc.arg(app)::text::uuid
 AND d.lease=sqlc.arg(lease)::text::uuid AND d.available_at>clock_timestamp()
 AND NOT EXISTS (SELECT 1 FROM apps a WHERE a.id=d.app_id)
), offloads AS (
 SELECT o.id,o.file_id,o.tenant_id FROM workflow_node_execution_offload o JOIN owner d ON d.tenant_id=o.tenant_id
 WHERE o.app_id=d.app_id OR EXISTS (
  SELECT 1 FROM workflow_node_executions n WHERE n.tenant_id=d.tenant_id AND n.id=o.node_execution_id
   AND n.triggered_from='workflow-tool'
   AND coalesce(nullif(n.process_data,'')::jsonb->>'workflow_tool_root_app_id',
     (SELECT r.app_id::text FROM workflow_runs r WHERE r.tenant_id=n.tenant_id AND r.id=n.workflow_run_id))=d.app_id::text)
), sources AS (
 SELECT 'offload'::text AS kind,o.id,o.file_id,o.tenant_id FROM offloads o
 UNION ALL
 SELECT 'draft'::text,f.id,f.upload_file_id,f.tenant_id FROM workflow_draft_variable_files f
 JOIN owner d ON d.tenant_id=f.tenant_id AND d.app_id=f.app_id
), files AS (
 SELECT s.kind,s.id,u.id AS upload_id,u.key AS object_key FROM sources s
 LEFT JOIN upload_files u ON u.id=s.file_id AND u.tenant_id=s.tenant_id
 AND NOT EXISTS (SELECT 1 FROM workflow_node_execution_offload x WHERE x.file_id=u.id AND NOT EXISTS (SELECT 1 FROM offloads o WHERE o.id=x.id))
 AND NOT EXISTS (SELECT 1 FROM workflow_draft_variable_files f WHERE f.upload_file_id=u.id AND
   (f.tenant_id<>s.tenant_id OR f.app_id<>sqlc.arg(app)::text::uuid))
 AND NOT EXISTS (SELECT 1 FROM message_files m WHERE m.upload_file_id=u.id)
 AND NOT EXISTS (SELECT 1 FROM upload_files another WHERE another.key=u.key AND another.id<>u.id)
 AND NOT EXISTS (SELECT 1 FROM tool_files t WHERE t.file_key=u.key)
 UNION ALL
 SELECT 'pause',p.id,NULL::uuid,CASE WHEN NOT EXISTS (
  SELECT 1 FROM workflow_pauses other WHERE other.state_object_key=p.state_object_key AND other.id<>p.id)
  THEN p.state_object_key END
 FROM workflow_pauses p JOIN workflow_runs r ON r.id=p.workflow_run_id
 JOIN owner d ON d.tenant_id=r.tenant_id AND d.app_id=r.app_id
 UNION ALL
 SELECT 'tool',t.id,NULL::uuid,t.file_key
 FROM tool_files t JOIN owner d ON d.tenant_id=t.tenant_id
 WHERE (EXISTS (SELECT 1 FROM conversations c WHERE c.id=t.conversation_id AND c.app_id=d.app_id)
   OR (t.conversation_id IS NULL AND EXISTS (SELECT 1 FROM end_users e WHERE e.id=t.user_id AND e.tenant_id=d.tenant_id AND e.app_id=d.app_id)))
 AND NOT EXISTS (SELECT 1 FROM message_files f LEFT JOIN messages m ON m.id=f.message_id
   WHERE f.upload_file_id=t.id AND (m.id IS NULL OR m.app_id<>d.app_id))
 AND NOT EXISTS (SELECT 1 FROM agent_call_files c WHERE c.tenant_id=d.tenant_id AND c.file_id=t.id)
 AND NOT EXISTS (SELECT 1 FROM tool_files another WHERE another.id<>t.id AND another.file_key=t.file_key)
 AND NOT EXISTS (SELECT 1 FROM upload_files u WHERE u.key=t.file_key)
)
SELECT f.kind::text AS kind,f.id::text AS object_id,coalesce(f.upload_id::text,'')::text AS upload_id,
 coalesce(f.object_key,'')::text AS object_key FROM files f LIMIT 100;

-- name: ForgetAppDeletionObjects :exec
WITH reasons AS (
 DELETE FROM workflow_pause_reasons WHERE pause_id=ANY(sqlc.arg(pauses)::text[]::uuid[])
), pauses AS (
 DELETE FROM workflow_pauses WHERE id=ANY(sqlc.arg(pauses)::text[]::uuid[])
), tools AS (
 DELETE FROM tool_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(tools)::text[]::uuid[])
), draft_vars AS (
 DELETE FROM workflow_draft_variables WHERE app_id=sqlc.arg(app)::text::uuid AND file_id=ANY(sqlc.arg(drafts)::text[]::uuid[])
), drafts AS (
 DELETE FROM workflow_draft_variable_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
   AND id=ANY(sqlc.arg(drafts)::text[]::uuid[])
), offloads AS (
 DELETE FROM workflow_node_execution_offload WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(offloads)::text[]::uuid[])
)
DELETE FROM upload_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(uploads)::text[]::uuid[]);
