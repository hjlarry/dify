-- name: WorkspaceMembers :one
WITH matching AS MATERIALIZED (
 SELECT a.id,a.name,a.email,a.avatar,a.status,j.role,a.last_login_at,a.last_active_at,a.created_at
 FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id
 WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND
 (NOT sqlc.arg(operators)::boolean OR j.role='dataset_operator') AND
 (sqlc.arg(keyword)::text='' OR strpos(lower(a.name),lower(sqlc.arg(keyword)::text))>0
    OR strpos(lower(a.email),lower(sqlc.arg(keyword)::text))>0)
), requested AS (
 SELECT m.* FROM matching m ORDER BY m.name,m.id
 LIMIT nullif(sqlc.arg(page_limit)::int,0) OFFSET sqlc.arg(page_offset)::bigint
)
SELECT json_build_object(
 'total',(SELECT count(*) FROM matching),
 'pending_total',(SELECT count(*) FROM matching WHERE status='pending'),
 'accounts',coalesce((SELECT json_agg(json_build_object(
  'id',r.id,'name',r.name,'email',r.email,'avatar',r.avatar,'role',r.role,'status',r.status,
  'avatar_url',CASE WHEN r.avatar LIKE 'http://%' OR r.avatar LIKE 'https://%' THEN r.avatar
   WHEN EXISTS(SELECT FROM upload_files f WHERE f.tenant_id=sqlc.arg(tenant)::text::uuid
    AND f.created_by=r.id AND f.created_by_role='account' AND f.id=CASE
     WHEN r.avatar ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN r.avatar::uuid END)
   THEN sqlc.arg(api)::text || '/console/api/accounts/' || r.id::text || '/avatars/' || r.avatar END,
  'last_login_at',floor(extract(epoch FROM r.last_login_at))::bigint,
  'last_active_at',floor(extract(epoch FROM r.last_active_at))::bigint,
  'created_at',floor(extract(epoch FROM r.created_at))::bigint
 ) ORDER BY r.name,r.id) FROM requested r),'[]'::json)
)::json AS page;

-- name: NonmemberEmails :many
SELECT a.id::text AS id,a.email FROM accounts a
WHERE a.id=ANY(sqlc.arg(accounts)::text[]::uuid[])
 AND NOT EXISTS(SELECT 1 FROM tenant_account_joins j
 WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND
 (NOT sqlc.arg(operators)::boolean OR j.role='dataset_operator') AND j.account_id=a.id);
