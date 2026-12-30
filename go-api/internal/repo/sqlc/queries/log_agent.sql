-- name: ExportAgentRows :many
-- Materialize only the requested hundred IDs. Agent binding and the
-- runtime app are validated again before reading any response payload.
WITH target AS (
 SELECT a.id,a.tenant_id,g.id AS agent_id FROM agents g
 JOIN apps a ON a.id=coalesce(g.backing_app_id,g.app_id) AND a.tenant_id=g.tenant_id
 WHERE g.id=sqlc.arg(agent)::text::uuid AND g.tenant_id=sqlc.arg(tenant)::text::uuid
 AND g.status='active' AND a.status='normal' AND a.mode='agent' AND a.id=sqlc.arg(app)::text::uuid
), payload AS (
 SELECT false AS workflow,m.id AS message_id,m.conversation_id,m.created_at,
   coalesce(nullif(u.session_id,''),c.from_end_user_id::text,'')::text AS user_id,
   coalesce(c.from_account_id::text,'')::text AS account_id,''::text AS title,
   m.query AS question,m.answer,coalesce(b.rating,'')::text AS rating,coalesce(b.content,'')::text AS feedback,
   CASE WHEN m.status='error' OR coalesce(m.error,'')<>'' THEN 'failed'
        WHEN m.status='paused' THEN 'paused' ELSE 'success' END::text AS state
 FROM target t JOIN messages m ON m.app_id=t.id
 JOIN conversations c ON c.id=m.conversation_id AND c.app_id=m.app_id
 LEFT JOIN end_users u ON u.id=c.from_end_user_id AND u.tenant_id=t.tenant_id
 LEFT JOIN LATERAL (
  SELECT f.rating,f.content FROM message_feedbacks f WHERE f.message_id=m.id AND f.app_id=m.app_id AND f.from_source='user'
  ORDER BY f.updated_at DESC,f.id DESC LIMIT 1
 ) b ON true
 WHERE m.id=ANY(sqlc.arg(web_ids)::text[]::uuid[])
 UNION ALL
 SELECT true,n.id,n.id,n.created_at,
   CASE WHEN n.created_by_role IN ('end_user','end-user') THEN coalesce(nullif(e.session_id,''),n.created_by::text) ELSE '' END,
   CASE WHEN n.created_by_role='account' THEN n.created_by::text ELSE '' END,
   n.title,coalesce(n.inputs,''),coalesce(n.outputs,''),'','',
   CASE WHEN n.status IN ('failed','exception','stopped') THEN 'failed'
        WHEN n.status IN ('paused','pending','running','retry') THEN 'paused' ELSE 'success' END
 FROM target t JOIN go_workflow_agent_executions w ON w.tenant_id=t.tenant_id AND w.agent_id=t.agent_id
 JOIN workflow_node_executions n ON n.id=w.execution_id AND n.tenant_id=t.tenant_id
 LEFT JOIN end_users e ON e.id=n.created_by AND e.tenant_id=t.tenant_id
 WHERE n.id=ANY(sqlc.arg(node_ids)::text[]::uuid[])
)
SELECT coalesce(p.workflow,false)::boolean AS workflow,coalesce(p.message_id::text,'')::text AS message_id,
 coalesce(p.conversation_id::text,'')::text AS conversation_id,p.created_at,coalesce(p.user_id,'')::text AS user_id,
 coalesce(p.account_id,'')::text AS account_id,coalesce(p.title,'')::text AS title,coalesce(p.question,'')::text AS question,
 coalesce(p.answer,'')::text AS answer,coalesce(p.rating,'')::text AS rating,coalesce(p.feedback,'')::text AS feedback,
 coalesce(p.state,'')::text AS state
FROM target t LEFT JOIN payload p ON true;
