-- name: DailyMessageStatistics :many
SELECT to_char(timezone(sqlc.arg(zone)::text,m.created_at AT TIME ZONE 'UTC'),'YYYY-MM-DD')::text AS day,count(*) AS messages,
 count(DISTINCT CASE sqlc.arg(metric)::text WHEN 'daily-conversations' THEN m.conversation_id
   WHEN 'daily-end-users' THEN m.from_end_user_id END) FILTER (WHERE sqlc.arg(metric)::text IN ('daily-conversations','daily-end-users')) AS unique_count,
 (sum(m.message_tokens)+sum(m.answer_tokens))::bigint AS tokens,
 coalesce(sum(m.total_price)::text,'')::text AS price,
 avg(m.provider_response_latency)::double precision AS latency,
 coalesce(sum(m.answer_tokens) / nullif(sum(m.provider_response_latency),0),0)::double precision AS tps
FROM messages m
WHERE m.app_id=sqlc.arg(app)::text::uuid AND m.invoke_from<>'debugger'
 AND (sqlc.narg(start_at)::timestamp IS NULL OR m.created_at >= sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR m.created_at < sqlc.narg(end_at)::timestamp)
GROUP BY day ORDER BY day;

-- name: DailySessionInteractions :many
-- These are lifetime message counts for sessions created on the selected day.
SELECT to_char(timezone(sqlc.arg(zone)::text,c.created_at AT TIME ZONE 'UTC'),'YYYY-MM-DD')::text AS day,count(*) AS messages,count(DISTINCT c.id) AS sessions
FROM conversations c JOIN messages m ON m.conversation_id=c.id AND m.app_id=c.app_id
WHERE c.app_id=sqlc.arg(app)::text::uuid AND m.invoke_from<>'debugger'
 AND (sqlc.narg(start_at)::timestamp IS NULL OR c.created_at >= sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR c.created_at < sqlc.narg(end_at)::timestamp)
GROUP BY day ORDER BY day;

-- name: DailyFeedbackStatistics :many
SELECT to_char(timezone(sqlc.arg(zone)::text,m.created_at AT TIME ZONE 'UTC'),'YYYY-MM-DD')::text AS day,count(m.id) AS messages,count(f.id) AS likes
FROM messages m LEFT JOIN message_feedbacks f ON f.message_id=m.id AND f.rating='like'
WHERE m.app_id=sqlc.arg(app)::text::uuid AND m.invoke_from<>'debugger'
 AND (sqlc.narg(start_at)::timestamp IS NULL OR m.created_at >= sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR m.created_at < sqlc.narg(end_at)::timestamp)
GROUP BY day ORDER BY day;

-- name: DailyWorkflowStatistics :many
SELECT to_char(timezone(sqlc.arg(zone)::text,r.created_at AT TIME ZONE 'UTC'),'YYYY-MM-DD')::text AS day,count(*) AS runs,count(DISTINCT r.created_by) FILTER (WHERE sqlc.arg(metric)::text IN ('workflow/daily-terminals','workflow/average-app-interactions')) AS terminals,
 coalesce(sum(r.total_tokens),0)::bigint AS tokens
FROM workflow_runs r
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.triggered_from='app-run'
 AND (sqlc.narg(start_at)::timestamp IS NULL OR r.created_at >= sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR r.created_at < sqlc.narg(end_at)::timestamp)
GROUP BY day ORDER BY day;
