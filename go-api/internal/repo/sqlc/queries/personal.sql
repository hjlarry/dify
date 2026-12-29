-- name: LockPersonalCredential :one
SELECT t.account_id::text AS account,t.secret_digest,t.resource_scope_mode,t.workspace_scope_mode
FROM personal_access_tokens t JOIN accounts a ON a.id=t.account_id
WHERE t.id=sqlc.arg(token)::text::uuid AND t.revoked_at IS NULL AND a.status='active'
 AND (t.expires_at IS NULL OR t.expires_at>timezone('UTC',clock_timestamp()))
FOR UPDATE OF t;

-- name: TouchPersonalCredential :execrows
UPDATE personal_access_tokens SET last_used_at=greatest(last_used_at,timezone('UTC',clock_timestamp()))
WHERE id=sqlc.arg(token)::text::uuid AND account_id=sqlc.arg(account)::text::uuid
 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>timezone('UTC',clock_timestamp()));

-- name: PersonalGrantRows :many
WITH owned AS (
 SELECT id FROM personal_access_tokens WHERE id=sqlc.arg(token)::text::uuid
 AND account_id=sqlc.arg(account)::text::uuid AND revoked_at IS NULL
)
SELECT r.resource_type::text AS kind,r.resource_id::text AS resource,r.workspace_id::text AS tenant
FROM personal_access_token_resources r JOIN owned t ON t.id=r.token_id
UNION ALL
SELECT ''::text,''::text,w.workspace_id::text
FROM personal_access_token_workspaces w JOIN owned t ON t.id=w.token_id;

-- name: PersonalResourceCandidates :many
-- A candidate is authorized against the membership of its own workspace.
-- Re-check the role used for the permission snapshot before returning rows.
WITH member AS (
 SELECT t.id,t.name,j.role,j.account_id FROM tenants t
 JOIN tenant_account_joins j ON j.tenant_id=t.id AND j.account_id=sqlc.arg(account)::text::uuid
 WHERE t.id=sqlc.arg(tenant)::text::uuid AND j.role=sqlc.arg(member_role)::text AND t.status='normal'
), candidates AS (
 SELECT a.id,a.name,'app'::text AS kind,m.name AS workspace FROM member m JOIN apps a ON a.tenant_id=m.id
 WHERE sqlc.arg(kind_filter)::text IN ('','app') AND NOT a.is_universal AND a.status='normal'
  AND a.mode IN ('advanced-chat','chat','agent-chat','workflow')
  AND (sqlc.arg(all_apps)::boolean OR a.maintainer=m.account_id OR a.id::text=ANY(sqlc.arg(app_ids)::text[]))
 UNION ALL
 SELECT d.id,d.name,'dataset'::text,m.name FROM member m JOIN datasets d ON d.tenant_id=m.id
 WHERE sqlc.arg(kind_filter)::text IN ('','dataset') AND coalesce(d.runtime_mode,'general')='general'
  AND CASE WHEN sqlc.arg(rbac)::boolean THEN
    sqlc.arg(all_datasets)::boolean OR d.id::text=ANY(sqlc.arg(dataset_ids)::text[])
    OR (sqlc.arg(own_datasets)::boolean AND d.maintainer=m.account_id)
   ELSE (m.role<>'dataset_operator' AND
     (d.permission='all_team_members' OR (d.permission='only_me' AND d.maintainer=m.account_id)))
    OR ((m.role='dataset_operator' OR d.permission='partial_members') AND EXISTS(
      SELECT 1 FROM dataset_permissions p WHERE p.tenant_id=d.tenant_id AND p.dataset_id=d.id
       AND p.account_id=m.account_id AND p.has_permission))
   END
)
SELECT c.id::text AS id,c.name,c.kind,c.workspace FROM candidates c
WHERE (sqlc.arg(keyword)::text='' OR strpos(lower(c.name),lower(sqlc.arg(keyword)::text))>0)
 AND (cardinality(sqlc.arg(wanted)::text[])=0 OR c.id::text=ANY(sqlc.arg(wanted)::text[]))
ORDER BY c.name COLLATE "C",c.kind,c.id LIMIT sqlc.arg(page_size)::bigint;

-- name: PersonalTokenCount :one
SELECT count(*) FROM personal_access_tokens WHERE account_id=sqlc.arg(account)::text::uuid AND revoked_at IS NULL;

-- name: PersonalTokenPage :many
SELECT t.id::text AS id,t.name,t.secret_last_four,t.created_at,t.expires_at,t.last_used_at,t.resource_scope_mode,t.workspace_scope_mode,t.version,
 (t.expires_at IS NOT NULL AND t.expires_at<=timezone('UTC',now()))::boolean AS expired
FROM personal_access_tokens t WHERE t.account_id=sqlc.arg(account)::text::uuid AND t.revoked_at IS NULL
 AND (sqlc.arg(token)::text='' OR t.id=nullif(sqlc.arg(token)::text,'')::uuid)
ORDER BY t.created_at DESC,t.id DESC LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint;

-- name: PersonalResourceSnapshots :many
SELECT r.token_id::text AS token,r.resource_id::text AS resource,r.workspace_id::text AS tenant,r.resource_type,
 r.display_name_snapshot,r.workspace_name_snapshot,coalesce(w.name,r.workspace_name_snapshot)::text AS workspace,
 (j.account_id IS NOT NULL AND w.status='normal')::boolean AS member, coalesce(j.current,false)::boolean AS active
FROM personal_access_token_resources r JOIN personal_access_tokens t ON t.id=r.token_id
LEFT JOIN tenants w ON w.id=r.workspace_id
LEFT JOIN tenant_account_joins j ON j.account_id=t.account_id AND j.tenant_id=r.workspace_id
WHERE t.account_id=sqlc.arg(account)::text::uuid AND t.revoked_at IS NULL AND r.token_id=ANY(sqlc.arg(tokens)::text[]::uuid[])
ORDER BY r.created_at,r.id;

-- name: PersonalWorkspaceSnapshots :many
SELECT r.token_id::text AS token,r.workspace_id::text AS tenant,
 CASE WHEN j.account_id IS NULL THEN r.display_name_snapshot ELSE w.name END::text AS workspace,coalesce(j.role,'')::text AS member_role
FROM personal_access_token_workspaces r JOIN personal_access_tokens t ON t.id=r.token_id
LEFT JOIN tenants w ON w.id=r.workspace_id AND w.status='normal'
LEFT JOIN tenant_account_joins j ON j.account_id=t.account_id AND j.tenant_id=w.id
WHERE t.account_id=sqlc.arg(account)::text::uuid AND t.revoked_at IS NULL AND r.token_id=ANY(sqlc.arg(tokens)::text[]::uuid[])
ORDER BY r.created_at,r.id;

-- name: RevokePersonalToken :execrows
UPDATE personal_access_tokens SET revoked_at=coalesce(revoked_at,timezone('UTC',now()))
WHERE id=sqlc.arg(token)::text::uuid AND account_id=sqlc.arg(account)::text::uuid;
