-- name: SearchLogIdentities :many
-- Only identities present on the admitted log surface can be returned.
-- Materialize the matching IDs before looking up accounts by name.
WITH visible AS MATERIALIZED (
 SELECT c.from_end_user_id AS end_id,c.from_account_id AS account_id
 FROM conversations c JOIN messages m ON m.app_id=c.app_id AND m.conversation_id=c.id
 WHERE sqlc.arg(surface)::text='agent' AND c.app_id=sqlc.arg(app)::text::uuid AND m.invoke_from<>'debugger'
 UNION
 SELECT CASE WHEN n.created_by_role IN ('end_user','end-user') THEN n.created_by END,
        CASE WHEN n.created_by_role='account' THEN n.created_by END
 FROM go_workflow_agent_executions b JOIN workflow_node_executions n ON n.id=b.execution_id
 WHERE sqlc.arg(surface)::text='agent' AND b.tenant_id=sqlc.arg(tenant)::text::uuid
 AND b.agent_id=nullif(sqlc.arg(agent)::text,'')::uuid
 UNION
 SELECT CASE WHEN c.from_source='api' THEN c.from_end_user_id END,
        CASE WHEN c.from_source='console' THEN c.from_account_id END
 FROM conversations c WHERE sqlc.arg(surface)::text='chat' AND c.app_id=sqlc.arg(app)::text::uuid
 AND NOT c.is_deleted AND (sqlc.arg(mode)::text<>'advanced-chat' OR c.invoke_from<>'debugger')
 UNION
 SELECT CASE WHEN l.created_by_role='end_user' THEN l.created_by END,CASE WHEN l.created_by_role='account' THEN l.created_by END
 FROM workflow_app_logs l JOIN workflow_runs r ON r.tenant_id=l.tenant_id AND r.app_id=l.app_id AND r.id=l.workflow_run_id
 WHERE sqlc.arg(surface)::text='workflow' AND l.tenant_id=sqlc.arg(tenant)::text::uuid AND l.app_id=sqlc.arg(app)::text::uuid
), hits AS (
 (SELECT u.id::text AS id,CASE WHEN sqlc.arg(surface)::text='workflow' AND u.session_id='' THEN u.id::text ELSE u.session_id END::text AS label,
 'end-user'::text AS source,(u.session_id=sqlc.arg(keyword)::text OR u.id::text=sqlc.arg(exact_id)::text) AS exact
 FROM end_users u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid AND u.id IN (SELECT end_id FROM visible)
 AND (u.id::text=sqlc.arg(exact_id) OR strpos(lower(u.session_id),lower(sqlc.arg(keyword)))>0)
 ORDER BY exact DESC,u.id LIMIT 20)
 UNION ALL
 (SELECT a.id::text AS id,a.name::text AS label,'account'::text AS source,false AS exact
 FROM accounts a WHERE a.id IN (SELECT account_id FROM visible)
 AND (a.id::text=sqlc.arg(exact_id) OR strpos(lower(a.name),lower(sqlc.arg(keyword)))>0)
 ORDER BY a.name,a.id LIMIT 20)
)
SELECT h.id,h.label,h.source FROM hits h ORDER BY h.source DESC,h.exact DESC,CASE WHEN h.source='account' THEN h.label END,h.id;
