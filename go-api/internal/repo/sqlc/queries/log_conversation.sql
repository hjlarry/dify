-- name: ExportConversationLogs :many
-- Page by conversation creation even when the date filter targets
-- updated_at. Keep candidate IDs on sparse pages so a keyword miss cannot
-- terminate the scan or reorder the next 500 conversations.
WITH candidates AS (
 SELECT c.id,c.created_at,c.app_id,c.name,c.introduction,c.from_end_user_id
 FROM conversations c JOIN apps a ON a.id=c.app_id
 WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND a.mode=sqlc.arg(mode)::text AND a.status='normal' AND NOT c.is_deleted
 AND (a.mode<>'advanced-chat' OR c.invoke_from<>'debugger')
 AND (NOT sqlc.arg(filtered)::boolean OR
   (c.from_source='api' AND c.from_end_user_id=ANY(sqlc.arg(users)::text[]::uuid[])) OR
   (c.from_source='console' AND c.from_account_id=ANY(sqlc.arg(accounts)::text[]::uuid[])))
 AND (sqlc.narg(start_at)::timestamp IS NULL OR
  (CASE WHEN sqlc.arg(created)::boolean THEN c.created_at ELSE c.updated_at END)>=sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR
  (CASE WHEN sqlc.arg(created)::boolean THEN c.created_at ELSE c.updated_at END)<=sqlc.narg(end_at)::timestamp)
 AND (sqlc.arg(preview)::boolean OR c.created_at<sqlc.arg(cutoff)::timestamp)
 AND (sqlc.narg(cursor_at)::timestamp IS NULL OR
     (c.created_at,c.id)>(sqlc.narg(cursor_at)::timestamp,sqlc.arg(cursor_id)::text::uuid))
 ORDER BY CASE WHEN NOT sqlc.arg(preview)::boolean THEN c.created_at END,CASE WHEN NOT sqlc.arg(preview)::boolean THEN c.id END
 LIMIT CASE WHEN sqlc.arg(preview)::boolean THEN NULL ELSE 500 END
), selection AS NOT MATERIALIZED (
 SELECT c.id,c.app_id,c.created_at,(sqlc.arg(keyword)::text='' OR EXISTS(
  SELECT FROM messages m WHERE m.app_id=c.app_id AND m.conversation_id=c.id AND (
   strpos(lower(m.query),lower(sqlc.arg(keyword)::text))>0 OR strpos(lower(m.answer),lower(sqlc.arg(keyword)::text))>0
   OR strpos(lower(c.name),lower(sqlc.arg(keyword)::text))>0 OR strpos(lower(c.introduction),lower(sqlc.arg(keyword)::text))>0
   OR strpos(lower(u.session_id),lower(sqlc.arg(keyword)::text))>0)))::boolean AS matched
 FROM candidates c LEFT JOIN end_users u ON u.id=c.from_end_user_id AND u.tenant_id=sqlc.arg(tenant)::text::uuid
), stats AS (
 SELECT count(*)::bigint AS total,coalesce(sum((SELECT count(*) FROM messages m
  WHERE m.app_id=s.app_id AND m.conversation_id=s.id)),0)::bigint AS messages
 FROM selection s WHERE sqlc.arg(preview)::boolean AND s.matched
)
SELECT stats.total,stats.messages,coalesce(p.id::text,'')::text AS id,p.created_at,coalesce(p.matched,false)::boolean AS matched,
 CASE WHEN p.matched AND sqlc.arg(mode)::text='advanced-chat' THEN coalesce((
  SELECT CASE max(CASE wr.status WHEN 'paused' THEN 3 WHEN 'failed' THEN 2 WHEN 'partial-succeeded' THEN 1 ELSE 0 END)
   WHEN 3 THEN 'paused' WHEN 2 THEN 'failed' WHEN 1 THEN 'partial-succeeded' WHEN 0 THEN 'succeeded' END
  FROM messages msg LEFT JOIN workflow_runs wr ON wr.id=msg.workflow_run_id AND wr.tenant_id=sqlc.arg(tenant)::text::uuid AND wr.app_id=msg.app_id
  WHERE msg.app_id=p.app_id AND msg.conversation_id=p.id AND msg.workflow_run_id IS NOT NULL
    AND msg.created_at<sqlc.arg(cutoff)::timestamp),'') ELSE '' END::text AS run_status
FROM stats LEFT JOIN selection p ON NOT sqlc.arg(preview)::boolean
ORDER BY p.created_at,p.id;

-- name: ExportConversationMessages :many
WITH page AS (
 SELECT m.id,m.conversation_id,m.app_id,m.created_at,m.query,m.answer,c.from_end_user_id,c.from_account_id
 FROM messages m JOIN conversations c ON c.id=m.conversation_id AND c.app_id=m.app_id
 JOIN apps a ON a.id=m.app_id AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.mode=sqlc.arg(mode)::text AND a.status='normal'
 WHERE m.app_id=sqlc.arg(app)::text::uuid AND NOT c.is_deleted AND m.created_at<sqlc.arg(cutoff)::timestamp
 AND m.conversation_id=ANY(sqlc.arg(ids)::text[]::uuid[])
 AND (sqlc.narg(cursor_at)::timestamp IS NULL OR
     (m.created_at,m.id)>(sqlc.narg(cursor_at)::timestamp,sqlc.arg(cursor_id)::text::uuid))
 ORDER BY m.created_at,m.id LIMIT 500
)
SELECT p.id::text AS message_id,p.conversation_id::text AS conversation_id,p.created_at,p.query,p.answer,
 coalesce(nullif(u.session_id,''),p.from_end_user_id::text,'')::text AS user_id,
 coalesce(p.from_account_id::text,'')::text AS account_id,coalesce(acc.name,'')::text AS account_name,
 coalesce(b.rating,'')::text AS rating,coalesce(b.content,'')::text AS feedback
FROM page p
LEFT JOIN end_users u ON u.id=p.from_end_user_id AND u.tenant_id=sqlc.arg(tenant)::text::uuid
LEFT JOIN accounts acc ON acc.id=p.from_account_id
LEFT JOIN LATERAL (
 SELECT f.rating,f.content FROM message_feedbacks f WHERE f.message_id=p.id AND f.app_id=p.app_id AND f.from_source='user'
 ORDER BY f.updated_at DESC,f.id DESC LIMIT 1
) b ON true
ORDER BY p.created_at,p.id;
