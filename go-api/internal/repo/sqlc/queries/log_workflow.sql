-- name: ExportWorkflowLogs :many
-- First apply the identity and date filters, then take the first matching
-- log per run. The keyset cursor must not change which log wins.
WITH logs AS NOT MATERIALIZED (
 SELECT l.id,l.workflow_run_id,l.tenant_id,l.app_id,l.created_by,l.created_by_role,l.created_at,l.created_from
 FROM workflow_app_logs l
 WHERE l.tenant_id=sqlc.arg(tenant)::text::uuid AND l.app_id=sqlc.arg(app)::text::uuid
 AND (sqlc.narg(start_at)::timestamp IS NULL OR l.created_at>=sqlc.narg(start_at)::timestamp)
 AND (sqlc.narg(end_at)::timestamp IS NULL OR l.created_at<=sqlc.narg(end_at)::timestamp)
 AND (sqlc.arg(preview)::boolean OR l.created_at<sqlc.arg(cutoff)::timestamp)
 AND (NOT sqlc.arg(filtered)::boolean
  OR (l.created_by_role='end_user' AND l.created_by=ANY(sqlc.arg(users)::text[]::uuid[]))
  OR (l.created_by_role='account' AND l.created_by=ANY(sqlc.arg(accounts)::text[]::uuid[])))
), matching AS NOT MATERIALIZED (
 SELECT l.id AS log_id,l.created_at,l.created_by,l.created_by_role,l.created_from,
        r.id AS run_id,r.status,r.inputs,r.outputs,r.triggered_from,l.tenant_id
 FROM logs l JOIN workflow_runs r ON r.id=l.workflow_run_id AND r.tenant_id=l.tenant_id AND r.app_id=l.app_id
 WHERE (sqlc.arg(preview)::boolean OR r.created_at<sqlc.arg(cutoff)::timestamp)
 AND (sqlc.arg(status_)::text='' OR r.status=sqlc.arg(status_)::text)
 AND (sqlc.arg(keyword)::text='' OR r.id::text=sqlc.arg(run_)::text
  OR strpos(lower(r.inputs),lower(left(sqlc.arg(keyword)::text,30)))>0
  OR strpos(lower(r.outputs),lower(left(sqlc.arg(keyword)::text,30)))>0
  OR (r.created_by_role='end_user' AND EXISTS (
   SELECT FROM end_users u WHERE u.tenant_id=r.tenant_id AND u.id=r.created_by
    AND strpos(lower(u.session_id),lower(left(sqlc.arg(keyword)::text,30)))>0)))
 AND NOT EXISTS (SELECT FROM logs prior WHERE prior.workflow_run_id=l.workflow_run_id
                 AND (prior.created_at,prior.id)<(l.created_at,l.id))
), page AS (
 SELECT m.* FROM matching m WHERE NOT sqlc.arg(preview)::boolean
 AND (sqlc.narg(cursor_at)::timestamp IS NULL OR
     (m.created_at,m.log_id)>(sqlc.narg(cursor_at)::timestamp,sqlc.arg(cursor_id)::text::uuid))
 ORDER BY m.created_at,m.log_id LIMIT 100
)
SELECT stats.total,p.created_at,coalesce(p.log_id::text,'')::text AS log_id,
 coalesce(p.run_id::text,'')::text AS run_id,coalesce(p.inputs,'')::text AS inputs,
 coalesce(p.outputs,'')::text AS outputs,coalesce(p.status,'')::text AS status,
 coalesce(CASE WHEN p.triggered_from IS NULL OR p.triggered_from='app-run' THEN p.created_from ELSE p.triggered_from END,'')::text AS trigger_by,
 CASE WHEN p.created_by_role='end_user' THEN coalesce(nullif(e.session_id,''),p.created_by::text) ELSE '' END::text AS user_id,
 CASE WHEN p.created_by_role='account' THEN p.created_by::text ELSE '' END::text AS account_id,
 coalesce(a.name,'')::text AS account_name
FROM (SELECT count(*) AS total FROM matching WHERE sqlc.arg(preview)::boolean) stats
LEFT JOIN page p ON true
LEFT JOIN end_users e ON p.created_by_role='end_user' AND e.id=p.created_by AND e.tenant_id=p.tenant_id
LEFT JOIN accounts a ON p.created_by_role='account' AND a.id=p.created_by
ORDER BY p.created_at,p.log_id;
