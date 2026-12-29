-- name: ChatLogIndex :many
-- Select IDs before aggregating messages. Keep a count on empty pages too.
WITH eligible AS (
 SELECT c.id,CASE WHEN sqlc.arg(created)::boolean THEN c.created_at ELSE c.updated_at END AS stamp
 FROM conversations c JOIN apps a ON a.id=c.app_id
 LEFT JOIN end_users u ON u.id=c.from_end_user_id AND u.tenant_id=a.tenant_id AND u.app_id=a.id
 WHERE c.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
 AND a.mode=sqlc.arg(mode)::text AND NOT c.is_deleted
 AND (NOT sqlc.arg(filtered)::boolean
    OR (c.from_source='api' AND c.from_end_user_id=ANY(sqlc.arg(users)::text[]::uuid[]))
    OR (c.from_source='console' AND c.from_account_id=ANY(sqlc.arg(accounts)::text[]::uuid[])))
 AND (sqlc.arg(keyword)::text='' OR EXISTS(
   SELECT 1 FROM messages m WHERE m.conversation_id=c.id AND m.app_id=c.app_id AND (
    strpos(lower(m.query),lower(sqlc.arg(keyword)::text))>0 OR strpos(lower(m.answer),lower(sqlc.arg(keyword)::text))>0
    OR strpos(lower(c.name),lower(sqlc.arg(keyword)::text))>0 OR strpos(lower(c.introduction),lower(sqlc.arg(keyword)::text))>0
    OR strpos(lower(u.session_id),lower(sqlc.arg(keyword)::text))>0)))
), filtered AS MATERIALIZED (
 SELECT e.id,e.stamp FROM eligible e
 WHERE (sqlc.narg(start_at)::timestamp IS NULL OR e.stamp>=sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR e.stamp<sqlc.narg(end_at)::timestamp)
), page AS (
 SELECT d.id,d.stamp FROM filtered d
 ORDER BY CASE WHEN sqlc.arg(ascending)::boolean THEN d.stamp END,d.stamp DESC,
   CASE WHEN sqlc.arg(ascending)::boolean THEN d.id END,d.id DESC
 LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(skip_rows)::bigint
)
SELECT coalesce(p.id::text,'')::text AS id,stats.total::bigint AS total
FROM (SELECT count(*) AS total FROM filtered) stats LEFT JOIN page p ON true
ORDER BY CASE WHEN sqlc.arg(ascending)::boolean THEN p.stamp END,p.stamp DESC,
 CASE WHEN sqlc.arg(ascending)::boolean THEN p.id END,p.id DESC;

-- name: ChatLogRows :many
SELECT c.id::text AS id,c.name,c.mode,c.status,c.from_source,c.from_end_user_id,u.session_id,
 c.from_account_id,v.name AS account_name,c.read_at,c.created_at,c.updated_at,c.introduction,
 coalesce(nullif(c.summary,''),(SELECT m.query FROM messages m WHERE m.conversation_id=c.id AND m.app_id=c.app_id ORDER BY m.created_at,m.id LIMIT 1),'')::text AS summary,
 coalesce(c.override_model_configs,'')::text AS overrides,(cfg.id IS NOT NULL)::boolean AS has_config,
 cfg.opening_statement,cfg.suggested_questions,cfg.model,cfg.user_input_form,cfg.pre_prompt,cfg.agent_mode,
 stats.messages::bigint AS messages,stats.runs::bigint AS runs,stats.succeeded::bigint AS succeeded,
 stats.failed::bigint AS failed,stats.partial::bigint AS partial,stats.paused::bigint AS paused,
 f.likes::bigint AS likes,f.dislikes::bigint AS dislikes,f.admin_likes::bigint AS admin_likes,f.admin_dislikes::bigint AS admin_dislikes
FROM conversations c JOIN apps a ON a.id=c.app_id
LEFT JOIN end_users u ON u.id=c.from_end_user_id AND u.tenant_id=a.tenant_id AND u.app_id=c.app_id
LEFT JOIN accounts v ON v.id=c.from_account_id
LEFT JOIN app_model_configs cfg ON cfg.id=c.app_model_config_id AND cfg.app_id=c.app_id
CROSS JOIN LATERAL (
 SELECT count(*) AS messages,count(m.workflow_run_id) AS runs,
 count(*) FILTER (WHERE r.status='succeeded') AS succeeded,count(*) FILTER (WHERE r.status='failed') AS failed,
 count(*) FILTER (WHERE r.status='partial-succeeded') AS partial,count(*) FILTER (WHERE r.status='paused') AS paused
 FROM messages m LEFT JOIN workflow_runs r ON r.id=m.workflow_run_id AND r.app_id=m.app_id AND r.tenant_id=a.tenant_id
 WHERE m.app_id=c.app_id AND m.conversation_id=c.id
) stats
CROSS JOIN LATERAL (
 SELECT count(*) FILTER (WHERE b.from_source='user' AND b.rating='like') AS likes,
 count(*) FILTER (WHERE b.from_source='user' AND b.rating='dislike') AS dislikes,
 count(*) FILTER (WHERE b.from_source='admin' AND b.rating='like') AS admin_likes,
 count(*) FILTER (WHERE b.from_source='admin' AND b.rating='dislike') AS admin_dislikes
 FROM message_feedbacks b WHERE b.app_id=c.app_id AND b.conversation_id=c.id
) f
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal' AND a.id=sqlc.arg(app)::text::uuid
 AND a.mode=sqlc.arg(mode)::text AND c.id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: MarkChatLogRead :exec
UPDATE conversations c SET read_account_id=sqlc.arg(viewer)::text::uuid,read_at=timezone('UTC',now())
FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.status='normal'
 AND a.mode=sqlc.arg(mode)::text AND c.app_id=a.id AND c.id=sqlc.arg(conversation)::text::uuid AND c.read_at IS NULL;
