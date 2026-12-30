-- name: DeploymentUser :one
SELECT u.id::text FROM end_users u
JOIN apps a ON a.id=u.app_id AND a.tenant_id=u.tenant_id
WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid AND u.app_id=sqlc.arg(app)::text::uuid
 AND u.type='app-deploy' AND u.session_id=sqlc.arg(session)::text
ORDER BY u.created_at,u.id LIMIT 1;

-- Serialize first use with the Python implementation and application removal.
-- name: LockFileGrantApp :one
SELECT id::text FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(app)::text::uuid FOR UPDATE;

-- name: AddDeploymentUser :one
INSERT INTO end_users(tenant_id,app_id,type,session_id,external_user_id,is_anonymous)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,'app-deploy',
 sqlc.arg(session)::text,sqlc.arg(external_id)::text,sqlc.arg(anonymous)::boolean)
RETURNING id::text;

-- name: DeploymentUserExists :one
SELECT EXISTS(SELECT 1 FROM end_users u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid
 AND u.app_id=sqlc.arg(app)::text::uuid AND u.id=sqlc.arg(owner)::text::uuid AND u.type='app-deploy')::boolean AS present;

-- name: DeploymentFiles :many
SELECT f.id::text AS id,'upload'::text AS kind,f.name::text AS name,f.size::bigint AS size,f.extension::text AS extension,
 coalesce(f.mime_type,'')::text AS media
FROM upload_files f WHERE f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.created_by_role='end_user'
 AND f.created_by=sqlc.arg(owner)::text::uuid AND f.id=ANY(sqlc.arg(uploads)::text[]::uuid[])
UNION ALL
SELECT t.id::text,'tool'::text,coalesce(t.name,'')::text,t.size::bigint,''::text,coalesce(t.mimetype,'')::text
FROM tool_files t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.user_id=sqlc.arg(owner)::text::uuid
 AND t.agent_run_id IS NULL AND t.id=ANY(sqlc.arg(tools)::text[]::uuid[]);
