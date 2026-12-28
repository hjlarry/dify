-- name: ExecutionAppMode :one
SELECT a.mode FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: LogAccount :one
SELECT a.id::text AS id FROM accounts a JOIN tenant_account_joins t ON t.account_id=a.id
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND a.email=sqlc.arg(email)::text LIMIT 1;

-- name: WorkflowLogPage :many
WITH matching AS MATERIALIZED (
 SELECT l.id,l.created_at FROM workflow_app_logs l
 LEFT JOIN workflow_runs r ON r.id=l.workflow_run_id AND r.tenant_id=l.tenant_id AND r.app_id=l.app_id
 WHERE l.tenant_id=sqlc.arg(tenant)::text::uuid AND l.app_id=sqlc.arg(app)::text::uuid
 AND (sqlc.narg(before_)::timestamp IS NULL OR l.created_at<=sqlc.narg(before_)::timestamp)
 AND (sqlc.narg(after_)::timestamp IS NULL OR l.created_at>=sqlc.narg(after_)::timestamp)
 AND (sqlc.arg(status_)::text='' OR r.status=sqlc.arg(status_)::text)
 AND (sqlc.arg(account)::text='' OR (l.created_by_role='account' AND l.created_by::text=sqlc.arg(account)::text))
 AND (sqlc.arg(session_)::text='' OR (l.created_by_role='end_user' AND EXISTS (
  SELECT 1 FROM end_users u WHERE u.id=l.created_by AND u.tenant_id=l.tenant_id AND u.app_id=l.app_id AND u.session_id=sqlc.arg(session_)::text)))
 AND (NOT sqlc.arg(filtered)::boolean OR (l.created_by_role='end_user' AND l.created_by::text=ANY(sqlc.arg(end_users)::text[]))
  OR (l.created_by_role='account' AND l.created_by::text=ANY(sqlc.arg(accounts)::text[])))
 AND (sqlc.arg(keyword)::text='' OR r.id::text=sqlc.arg(run_id)::text
  OR strpos(lower(r.inputs),lower(sqlc.arg(keyword)::text))>0 OR strpos(lower(r.outputs),lower(sqlc.arg(keyword)::text))>0
  OR (r.created_by_role='end_user' AND EXISTS(
   SELECT 1 FROM end_users e WHERE e.id=r.created_by AND e.tenant_id=r.tenant_id AND e.app_id=r.app_id
   AND strpos(lower(e.session_id),lower(sqlc.arg(keyword)::text))>0)))
), page AS (
 SELECT m.id,m.created_at FROM matching m ORDER BY m.created_at DESC,m.id DESC LIMIT sqlc.arg(size_)::int OFFSET sqlc.arg(skip_)::int
)
SELECT stats.total,coalesce(l.id::text,'')::text AS log_id,l.created_at,l.created_from,l.created_by_role,
 CASE WHEN u.id IS NOT NULL THEN jsonb_build_object('id',u.id,'name',u.name,'email',u.email) END::jsonb AS account,
 CASE WHEN e.id IS NOT NULL THEN jsonb_build_object('id',e.id,'type',e.type,'session_id',e.session_id,'is_anonymous',false) END::jsonb AS end_user,
 CASE WHEN r.id IS NOT NULL THEN jsonb_build_object('id',r.id,'version',r.version,'status',r.status,'triggered_from',r.triggered_from,
  'error',r.error,'total_tokens',r.total_tokens,'total_steps',r.total_steps,'elapsed_time',r.elapsed_time,'exceptions_count',r.exceptions_count,
  'created_at',floor(extract(epoch FROM r.created_at))::bigint,'finished_at',floor(extract(epoch FROM r.finished_at))::bigint) END::jsonb AS run,
 CASE WHEN sqlc.arg(detail)::boolean THEN jsonb_build_object('trigger_metadata',
  (SELECT t.trigger_metadata FROM workflow_trigger_logs t WHERE t.tenant_id=l.tenant_id AND t.app_id=l.app_id AND t.workflow_run_id=l.workflow_run_id ORDER BY t.created_at DESC LIMIT 1)) END::jsonb AS details
FROM (SELECT count(*)::bigint AS total FROM matching) AS stats
LEFT JOIN page p ON true LEFT JOIN workflow_app_logs l ON l.id=p.id
LEFT JOIN workflow_runs r ON r.id=l.workflow_run_id AND r.tenant_id=l.tenant_id AND r.app_id=l.app_id
LEFT JOIN accounts u ON l.created_by_role='account' AND u.id=l.created_by
LEFT JOIN end_users e ON l.created_by_role='end_user' AND e.id=l.created_by AND e.tenant_id=l.tenant_id AND e.app_id=l.app_id
ORDER BY p.created_at DESC,p.id DESC;
