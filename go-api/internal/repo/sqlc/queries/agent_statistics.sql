-- name: AgentStatistics :many
-- Apply source ownership before aggregation. Chatflow is billed by message,
-- standalone workflows by run, and delegated conversations by terminal call.
WITH bound AS NOT MATERIALIZED (
 SELECT b.* FROM go_workflow_agent_executions b
 WHERE sqlc.arg(workflow_source)::boolean
 AND b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid
 AND (sqlc.arg(source_app)::text='' OR b.app_id::text=sqlc.arg(source_app))
 AND (sqlc.arg(workflow)::text='' OR b.workflow_id::text=sqlc.arg(workflow))
 AND (sqlc.arg(release)::text='' OR b.workflow_version=sqlc.arg(release))
 AND (sqlc.arg(node)::text='' OR b.node_id=sqlc.arg(node))
), incoming AS NOT MATERIALIZED (
 SELECT k.id,k.context_id,x.parent_agent_id FROM agent_calls k
 JOIN conversations c ON c.id=k.context_id AND c.app_id=sqlc.arg(app)::text::uuid AND NOT c.is_deleted
 JOIN messages t ON t.id=k.id AND t.app_id=c.app_id AND t.conversation_id=c.id
 LEFT JOIN agent_call_contexts x ON x.id=k.context_id AND x.tenant_id=k.tenant_id AND x.target_kind=k.target_kind AND x.target_id=k.target_id
 WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.target_kind='dify' AND k.target_id=sqlc.arg(agent)::text::uuid
), selected AS (
 SELECT m.id,'webapp'::text AS origin FROM messages m
 WHERE sqlc.arg(web_source)::boolean AND m.app_id=sqlc.arg(app)::text::uuid
 AND (sqlc.arg(invoke)::text='' OR m.invoke_from=sqlc.arg(invoke))
 AND (sqlc.narg(start_at)::timestamp IS NULL OR m.created_at>=sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR m.created_at<sqlc.narg(end_at)::timestamp)
 AND (NOT sqlc.arg(split_callers)::boolean OR (
  EXISTS (SELECT 1 FROM conversations c WHERE c.id=m.conversation_id AND c.app_id=m.app_id)
  AND (m.invoke_from<>'debugger' OR (m.invoke_from IS NULL AND EXISTS(SELECT 1 FROM incoming i WHERE i.id=m.id)))
  AND CASE WHEN sqlc.arg(direct)::boolean THEN NOT EXISTS(SELECT 1 FROM incoming i WHERE i.context_id=m.conversation_id)
           ELSE EXISTS(SELECT 1 FROM incoming i WHERE i.context_id=m.conversation_id AND i.parent_agent_id=ANY(sqlc.arg(callers)::text[]::uuid[])) END
 ))
 UNION ALL
 SELECT m.id,'chatflow'::text AS origin FROM messages m
 JOIN (SELECT DISTINCT b.run_id,b.run_app_id FROM bound b WHERE b.run_type='chat') chat
  ON chat.run_id=m.workflow_run_id AND chat.run_app_id=m.app_id
 WHERE (sqlc.narg(start_at)::timestamp IS NULL OR m.created_at>=sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR m.created_at<sqlc.narg(end_at)::timestamp)
), per_run AS (
 SELECT b.run_id,b.run_creator,b.run_creator_role,b.run_created_at,
 sum(coalesce(nullif(n.execution_metadata::jsonb->>'total_tokens','')::bigint,
              nullif(n.execution_metadata::jsonb#>>'{agent_log,agent_backend,usage,total_tokens}','')::bigint,0)) AS tokens,
 sum(coalesce(nullif(n.execution_metadata::jsonb->>'total_price','')::numeric(65,30),
              nullif(n.execution_metadata::jsonb#>>'{agent_log,agent_backend,usage,total_price}','')::numeric(65,30),0)) AS price,
 sum(coalesce(n.elapsed_time,0)) AS latency,
 sum(coalesce(nullif(n.execution_metadata::jsonb#>>'{agent_log,agent_backend,usage,completion_tokens}','')::bigint,0)) AS answers
 FROM bound b JOIN workflow_node_executions n ON n.id=b.execution_id
 WHERE b.run_type<>'chat'
 AND (sqlc.narg(start_at)::timestamp IS NULL OR b.run_created_at>=sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR b.run_created_at<sqlc.narg(end_at)::timestamp)
 GROUP BY b.run_id,b.run_creator,b.run_creator_role,b.run_created_at
), daily AS (
 SELECT to_char(timezone(sqlc.arg(zone)::text,m.created_at AT TIME ZONE 'UTC'),'YYYY-MM-DD') AS day,
 count(*) AS messages,count(DISTINCT m.conversation_id) AS sessions,count(DISTINCT m.from_end_user_id) AS users,
 sum(m.message_tokens::bigint+m.answer_tokens) AS tokens,nullif(sum(m.total_price),0) AS price,
 sum(m.provider_response_latency) AS latency,sum(m.answer_tokens) AS answers,count(f.id) AS likes
 FROM selected s JOIN messages m ON m.id=s.id
 LEFT JOIN message_feedbacks f ON f.message_id=m.id AND f.rating='like'
 GROUP BY day,s.origin
 UNION ALL
 SELECT to_char(timezone(sqlc.arg(zone)::text,p.run_created_at AT TIME ZONE 'UTC'),'YYYY-MM-DD') AS day,
 count(*) AS messages,count(*) AS sessions,count(DISTINCT CASE WHEN p.run_creator_role='end_user' THEN p.run_creator END) AS users,
 sum(p.tokens) AS tokens,nullif(sum(p.price),0) AS price,sum(p.latency) AS latency,sum(p.answers) AS answers,0 AS likes
 FROM per_run p GROUP BY day
)
SELECT coalesce(d.day,'')::text AS day,coalesce(sum(d.messages),0)::bigint AS messages,
 coalesce(sum(d.sessions),0)::bigint AS sessions,coalesce(sum(d.users),0)::bigint AS users,
 coalesce(sum(d.tokens),0)::bigint AS tokens,coalesce(sum(d.price)::text,'0')::text AS price,
 coalesce(sum(d.latency),0)::double precision AS latency,coalesce(sum(d.answers),0)::bigint AS answers,
 coalesce(sum(d.likes),0)::bigint AS likes
FROM daily d GROUP BY GROUPING SETS ((d.day),()) ORDER BY day;
