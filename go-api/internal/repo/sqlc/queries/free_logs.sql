-- name: FreeLogTenants :many
SELECT id::text AS id FROM tenants
WHERE (sqlc.arg(after_id)::text='' OR id>nullif(sqlc.arg(after_id)::text,'')::uuid)
 AND created_at>=timestamp '2023-04-03 08:59:24' AND created_at<sqlc.arg(end_at)::timestamp
ORDER BY id LIMIT 100;

-- Read one page twice, once before storage I/O and again in the deleting
-- transaction. Compare the raw database values, including non-exported
-- fields. A conversation preview accounts for its earlier message pass.
-- name: FreeLogPage :many
WITH source AS NOT MATERIALIZED (
 SELECT m.id,m.app_id,m.workflow_run_id AS run_id,true AS message_source FROM messages m JOIN apps a ON a.id=m.app_id
 WHERE (sqlc.arg(kind)::text='messages' OR (sqlc.arg(preview)::boolean AND sqlc.arg(kind)::text='conversations')) AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND m.created_at<sqlc.arg(before_at)::timestamp
 AND NOT EXISTS(SELECT FROM message_feedbacks f WHERE f.message_id=m.id AND f.app_id<>m.app_id)
 AND NOT EXISTS(SELECT FROM go_message_tasks t WHERE t.message_id=m.id AND t.expires_at>now())
 AND NOT EXISTS(SELECT FROM agent_calls k WHERE k.id=m.id AND k.terminal_at IS NULL)
 AND NOT EXISTS(SELECT FROM go_conversation_deletions d WHERE d.conversation_id=m.conversation_id)
 UNION ALL
 SELECT c.id,c.app_id,NULL::uuid,false FROM conversations c JOIN apps a ON a.id=c.app_id
 WHERE sqlc.arg(kind)::text='conversations' AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND c.updated_at<sqlc.arg(before_at)::timestamp
 AND NOT EXISTS(SELECT FROM go_conversation_deletions d WHERE d.conversation_id=c.id)
 AND NOT EXISTS(SELECT FROM agent_calls k WHERE k.context_id=c.id AND k.terminal_at IS NULL)
 UNION ALL
 SELECT n.id,n.app_id,n.workflow_run_id,false FROM workflow_node_executions n
 WHERE sqlc.arg(kind)::text='workflow_node_executions' AND n.tenant_id=sqlc.arg(tenant)::text::uuid
 AND n.created_at<sqlc.arg(before_at)::timestamp AND n.status NOT IN ('running','pending','paused','queued','retrying')
 UNION ALL
 SELECT r.id,r.app_id,r.id,false FROM workflow_runs r
 WHERE sqlc.arg(kind)::text='workflow_runs' AND r.tenant_id=sqlc.arg(tenant)::text::uuid
 AND r.created_at<sqlc.arg(before_at)::timestamp
 UNION ALL
 SELECT l.id,l.app_id,l.workflow_run_id,false FROM workflow_app_logs l
 WHERE sqlc.arg(kind)::text='workflow_app_logs' AND l.tenant_id=sqlc.arg(tenant)::text::uuid
 AND l.created_at<sqlc.arg(before_at)::timestamp
), eligible AS NOT MATERIALIZED (
 SELECT s.id,s.app_id,s.message_source FROM source s
 WHERE NOT EXISTS(SELECT FROM apps a WHERE a.id=s.app_id AND a.tenant_id<>sqlc.arg(tenant)::text::uuid)
 AND NOT EXISTS(SELECT FROM go_app_deletions d WHERE d.app_id=s.app_id)
 AND NOT EXISTS(SELECT FROM workflow_runs r WHERE r.id=s.run_id AND
  (r.tenant_id<>sqlc.arg(tenant)::text::uuid OR r.type NOT IN ('chat','chatflow','workflow')
   OR r.status NOT IN ('succeeded','failed','partial-succeeded','stopped')))
 AND NOT EXISTS(SELECT FROM go_workflow_jobs j WHERE j.run_id=s.run_id
  AND (j.tenant_id<>sqlc.arg(tenant)::text::uuid OR (sqlc.arg(kind)::text='workflow_runs' AND j.app_id<>s.app_id) OR j.state<>'finished' OR j.effect_pending))
 AND NOT EXISTS(SELECT FROM go_workflow_form_mail f WHERE f.run_id=s.run_id AND f.failed_at IS NULL)
 AND NOT EXISTS(SELECT FROM workflow_pauses p WHERE p.workflow_run_id=s.run_id AND p.resumed_at IS NULL)
 AND NOT EXISTS(SELECT FROM workflow_trigger_logs l WHERE l.workflow_run_id=s.run_id AND l.status IN ('pending','queued','running','paused','retrying'))
 AND NOT EXISTS(SELECT FROM agent_calls k WHERE k.terminal_at IS NULL AND (k.parent_run_id=s.run_id OR k.root_run_id=s.run_id))
 AND NOT EXISTS(SELECT FROM go_message_tasks t JOIN messages m ON t.message_id=m.id WHERE m.workflow_run_id=s.run_id AND t.expires_at>now())
), batch AS MATERIALIZED (
 SELECT s.id FROM eligible s
 WHERE s.message_source=(sqlc.arg(kind)::text='messages')
 AND (sqlc.arg(after_id)::text='' OR s.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
 AND (sqlc.arg(kind)::text<>'conversations' OR NOT EXISTS(
   SELECT FROM messages m WHERE m.conversation_id=s.id
    AND (NOT sqlc.arg(preview)::boolean OR NOT EXISTS(
     SELECT FROM eligible e WHERE e.message_source AND e.id=m.id AND e.app_id=s.app_id))))
 ORDER BY s.id LIMIT sqlc.arg(batch_size)::int
)
SELECT 'messages'::text AS table_name,m.id::text AS id,row_to_json(m)::text AS body
 FROM messages m JOIN batch b ON m.id=b.id WHERE sqlc.arg(kind)::text='messages'
UNION ALL SELECT 'message_feedbacks',f.id::text,row_to_json(f)::text FROM message_feedbacks f
 JOIN batch b ON f.message_id=b.id WHERE sqlc.arg(kind)::text='messages'
UNION ALL SELECT 'message_files',f.id::text,row_to_json(f)::text FROM message_files f
 JOIN batch b ON f.message_id=b.id WHERE sqlc.arg(kind)::text='messages'
UNION ALL SELECT 'message_chains',f.id::text,row_to_json(f)::text FROM message_chains f
 JOIN batch b ON f.message_id=b.id WHERE sqlc.arg(kind)::text='messages'
UNION ALL SELECT 'message_agent_thoughts',f.id::text,row_to_json(f)::text FROM message_agent_thoughts f
 JOIN batch b ON f.message_id=b.id WHERE sqlc.arg(kind)::text='messages'
UNION ALL SELECT 'dataset_retriever_resources',f.id::text,row_to_json(f)::text FROM dataset_retriever_resources f
 JOIN batch b ON f.message_id=b.id WHERE sqlc.arg(kind)::text='messages'
UNION ALL SELECT 'conversations',r.id::text,row_to_json(r)::text FROM conversations r
 JOIN batch b ON r.id=b.id WHERE sqlc.arg(kind)::text='conversations'
UNION ALL SELECT 'workflow_node_executions',r.id::text,row_to_json(r)::text FROM workflow_node_executions r
 JOIN batch b ON r.id=b.id WHERE sqlc.arg(kind)::text='workflow_node_executions'
UNION ALL SELECT 'workflow_runs',r.id::text,row_to_json(r)::text FROM workflow_runs r
 JOIN batch b ON r.id=b.id WHERE sqlc.arg(kind)::text='workflow_runs'
UNION ALL SELECT 'workflow_app_logs',r.id::text,row_to_json(r)::text FROM workflow_app_logs r
 JOIN batch b ON r.id=b.id WHERE sqlc.arg(kind)::text='workflow_app_logs'
ORDER BY table_name,id;

-- name: RemoveFreeConversations :execrows
DELETE FROM conversations c USING apps a WHERE c.id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND c.app_id=a.id AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT EXISTS(SELECT FROM messages m WHERE m.conversation_id=c.id);

-- name: RemoveFreeExecutions :execrows
DELETE FROM workflow_node_executions WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: RemoveFreeRuns :execrows
WITH jobs AS (
 DELETE FROM go_workflow_jobs WHERE run_id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND tenant_id=sqlc.arg(tenant)::text::uuid AND state='finished' AND NOT effect_pending
)
DELETE FROM workflow_runs WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: RemoveFreeAppLogs :execrows
DELETE FROM workflow_app_logs WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND tenant_id=sqlc.arg(tenant)::text::uuid;
