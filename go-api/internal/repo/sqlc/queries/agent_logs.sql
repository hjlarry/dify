-- name: AgentLogIndex :many
-- A conversation can match several source selectors. Prefer the last one
-- on the list; the message page instead merges all matching message IDs.
WITH incoming AS MATERIALIZED (
 SELECT k.context_id,k.id,x.parent_agent_id
 FROM agent_calls k
 JOIN conversations c ON c.id=k.context_id AND c.app_id=sqlc.arg(app)::text::uuid AND NOT c.is_deleted
 JOIN messages terminal ON terminal.id=k.id AND terminal.conversation_id=c.id AND terminal.app_id=c.app_id
 LEFT JOIN agent_call_contexts x ON x.tenant_id=k.tenant_id AND x.id=k.context_id
   AND x.target_kind=k.target_kind AND x.target_id=k.target_id
 WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.target_id=sqlc.arg(agent)::text::uuid AND k.target_kind='dify'
), matching AS (
 SELECT m.id AS message_id,c.id AS conversation_id,m.status,m.error,m.created_at,m.updated_at,
 greatest(array_position(sqlc.arg(scopes)::text[],m.invoke_from::text),
  CASE WHEN m.invoke_from<>'debugger' OR (m.invoke_from IS NULL AND EXISTS(SELECT 1 FROM incoming i WHERE i.id=m.id)) THEN
   greatest(array_position(sqlc.arg(scopes)::text[],'webapp'),
     CASE WHEN NOT EXISTS (SELECT 1 FROM incoming i WHERE i.context_id=c.id)
       THEN array_position(sqlc.arg(scopes)::text[],'direct')
       WHEN EXISTS (SELECT 1 FROM incoming i WHERE i.context_id=c.id AND i.parent_agent_id=ANY(sqlc.arg(callers)::text[]::uuid[]))
       THEN array_position(sqlc.arg(scopes)::text[],'caller') END)
  END) AS priority
 FROM messages m JOIN conversations c ON c.app_id=m.app_id AND c.id=m.conversation_id
 WHERE m.app_id=sqlc.arg(app)::text::uuid AND sqlc.arg(web)::boolean
 AND (sqlc.arg(detail)::text='' OR c.id=nullif(sqlc.arg(detail)::text,'')::uuid)
 AND (sqlc.narg(start_at)::timestamp IS NULL OR m.created_at>=sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR m.created_at<sqlc.narg(end_at)::timestamp)
 AND (NOT sqlc.arg(filtered)::boolean OR c.from_end_user_id=ANY(sqlc.arg(users)::text[]::uuid[])
     OR c.from_account_id=ANY(sqlc.arg(accounts)::text[]::uuid[]))
 AND (sqlc.arg(keyword)::text='' OR strpos(lower(m.query),lower(sqlc.arg(keyword)))>0
     OR strpos(lower(m.answer),lower(sqlc.arg(keyword)))>0
     OR (sqlc.arg(detail)='' AND strpos(lower(c.name),lower(sqlc.arg(keyword)))>0))
 AND (NOT sqlc.arg(by_status)::boolean
      OR ('paused'=ANY(sqlc.arg(statuses)::text[]) AND m.status='paused')
      OR ('failed'=ANY(sqlc.arg(statuses)::text[]) AND (m.status='error' OR m.error IS NOT NULL))
      OR ('success'=ANY(sqlc.arg(statuses)::text[]) AND m.status='normal' AND m.error IS NULL))
), executions AS (
 SELECT n.id,n.status,n.created_at,coalesce(n.finished_at,n.created_at) AS updated_at,
 greatest(array_position(sqlc.arg(scopes)::text[],'workflow'),
          array_position(sqlc.arg(scopes)::text[],'workflow:'||b.app_id::text),
          array_position(sqlc.arg(scopes)::text[],'workflow:'||b.app_id::text||':'||b.workflow_id::text||':'||b.workflow_version||':'||b.node_id)) AS priority
 FROM go_workflow_agent_executions b JOIN workflow_node_executions n ON n.id=b.execution_id
 JOIN apps a ON a.id=b.app_id
 WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid AND sqlc.arg(workflow)::boolean
 AND (sqlc.arg(detail)::text='' OR n.id=nullif(sqlc.arg(detail)::text,'')::uuid)
 AND (sqlc.narg(start_at)::timestamp IS NULL OR n.created_at>=sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR n.created_at<sqlc.narg(end_at)::timestamp)
 AND (NOT sqlc.arg(filtered)::boolean
     OR (n.created_by_role IN ('end_user','end-user') AND n.created_by=ANY(sqlc.arg(users)::text[]::uuid[]))
     OR (n.created_by_role='account' AND n.created_by=ANY(sqlc.arg(accounts)::text[]::uuid[])))
 AND (sqlc.arg(keyword)::text='' OR strpos(lower(n.inputs),lower(sqlc.arg(keyword)))>0
     OR strpos(lower(n.outputs),lower(sqlc.arg(keyword)))>0 OR strpos(lower(n.error),lower(sqlc.arg(keyword)))>0
     OR strpos(lower(n.title),lower(sqlc.arg(keyword)))>0 OR strpos(lower(a.name),lower(sqlc.arg(keyword)))>0)
 AND (NOT sqlc.arg(by_status)::boolean
     OR ('paused'=ANY(sqlc.arg(statuses)::text[]) AND n.status IN ('pending','running','paused','retry'))
     OR ('failed'=ANY(sqlc.arg(statuses)::text[]) AND n.status IN ('failed','stopped','exception'))
     OR ('success'=ANY(sqlc.arg(statuses)::text[]) AND n.status='succeeded'))
), combined AS (
 SELECT CASE WHEN sqlc.arg(detail)::text='' THEN m.conversation_id ELSE m.message_id END AS id,
        false AS workflow,m.priority,count(*) AS message_count,max(m.created_at) AS created_at,max(m.updated_at) AS updated_at,
        CASE WHEN bool_or(m.status='paused') THEN 'paused'
             WHEN bool_or(m.status='error' OR m.error IS NOT NULL) THEN 'failed' ELSE 'success' END AS state
 FROM matching m WHERE m.priority IS NOT NULL GROUP BY 1,m.priority
 UNION ALL
 SELECT e.id,true AS workflow,e.priority,1 AS message_count,e.created_at,e.updated_at,
        CASE WHEN e.status IN ('paused','pending','running','retry') THEN 'paused'
             WHEN e.status IN ('failed','exception','stopped') THEN 'failed' ELSE 'success' END AS state
 FROM executions e WHERE e.priority IS NOT NULL
), dedup AS MATERIALIZED (
 SELECT DISTINCT ON (v.id,(sqlc.arg(detail)::text='' AND v.workflow)) v.*,
 date_trunc('second',CASE WHEN sqlc.arg(created)::boolean THEN v.created_at ELSE v.updated_at END) AS stamp
 FROM combined v ORDER BY v.id,(sqlc.arg(detail)::text='' AND v.workflow),v.priority DESC
), page AS (
 SELECT d.* FROM dedup d
 ORDER BY CASE WHEN sqlc.arg(ascending)::boolean THEN d.stamp END,d.stamp DESC,
 CASE WHEN sqlc.arg(ascending)::boolean THEN d.id END,d.id DESC
 LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(skip_rows)::bigint
)
SELECT stats.total,coalesce(p.id::text,'')::text AS id,coalesce(p.workflow,false)::boolean AS workflow,
 coalesce(p.message_count,0)::bigint AS message_count,coalesce(p.state,'')::text AS state,
 coalesce(floor(extract(epoch FROM p.created_at)),0)::bigint AS created_at,
 coalesce(floor(extract(epoch FROM p.updated_at)),0)::bigint AS updated_at,
 (i.id IS NOT NULL)::boolean AS delegated,coalesce(i.parent_agent_id::text,'')::text AS caller
FROM (SELECT count(*) AS total FROM dedup) stats LEFT JOIN page p ON true
LEFT JOIN LATERAL (SELECT t.id,t.parent_agent_id FROM incoming t WHERE t.context_id=p.id AND NOT p.workflow LIMIT 1) i ON true
ORDER BY CASE WHEN sqlc.arg(ascending)::boolean THEN p.stamp END,p.stamp DESC,
 CASE WHEN sqlc.arg(ascending)::boolean THEN p.id END,p.id DESC;

-- name: AgentLogHeaders :many
WITH items AS (
 SELECT c.id,false AS workflow,c.name AS title,c.from_account_id AS account_id,c.from_end_user_id AS user_id,
 (c.read_at IS NULL)::boolean AS unread,c.app_id,''::text AS workflow_id,''::text AS version,''::text AS node_id
 FROM conversations c
 WHERE c.app_id=sqlc.arg(app)::text::uuid AND c.id=ANY(sqlc.arg(conversations)::text[]::uuid[])
 UNION ALL
 SELECT n.id,true,n.title,CASE WHEN n.created_by_role='account' THEN n.created_by END,
 CASE WHEN n.created_by_role IN ('end_user','end-user') THEN n.created_by END,
 false,n.app_id,b.workflow_id::text,b.workflow_version,b.node_id
 FROM go_workflow_agent_executions b JOIN workflow_node_executions n ON n.id=b.execution_id
 WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid
 AND b.execution_id=ANY(sqlc.arg(executions)::text[]::uuid[])
)
SELECT h.id::text AS id,h.workflow,h.title,h.unread,h.app_id::text AS app_id,
 coalesce(h.user_id::text,'')::text AS user_id,coalesce(h.account_id::text,'')::text AS account_id,
 h.workflow_id,h.version,h.node_id,e.session_id,a.name,a.icon_type,a.icon,a.icon_background,
 coalesce(f.user_total,0)::bigint AS user_total,coalesce(f.user_positive,0)::bigint AS user_positive,
 coalesce(f.admin_total,0)::bigint AS admin_total,coalesce(f.admin_positive,0)::bigint AS admin_positive
FROM items h JOIN apps a ON a.id=h.app_id AND a.tenant_id=sqlc.arg(tenant)::text::uuid
LEFT JOIN end_users e ON e.tenant_id=a.tenant_id AND e.app_id=h.app_id AND e.id=h.user_id
LEFT JOIN LATERAL (
 SELECT count(*) FILTER (WHERE m.from_source='user') AS user_total,
 count(*) FILTER (WHERE m.from_source='user' AND m.rating='like') AS user_positive,
 count(*) FILTER (WHERE m.from_source='admin') AS admin_total,
 count(*) FILTER (WHERE m.from_source='admin' AND m.rating='like') AS admin_positive
 FROM message_feedbacks m WHERE m.app_id=h.app_id AND m.conversation_id=h.id
) f ON NOT h.workflow;

-- name: AgentLogTaskTitles :many
SELECT DISTINCT ON (c.id) c.id::text AS id,k.log_input
FROM conversations c JOIN agent_calls k ON k.context_id=c.id
JOIN messages m ON m.id=k.id AND m.app_id=c.app_id AND m.conversation_id=c.id AND m.invoke_from IS NULL
WHERE c.id=ANY(sqlc.arg(ids)::text[]::uuid[]) AND c.app_id=sqlc.arg(app)::text::uuid AND NOT c.is_deleted
 AND k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.target_kind='dify'
 AND k.target_id=sqlc.arg(agent)::text::uuid AND k.previous_call_id IS NULL
ORDER BY c.id,k.created_at,k.id;
