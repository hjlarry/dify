-- name: KnowledgeConnection :one
-- Recheck the token hash and live grant in the same snapshot as membership
-- and selections. Refresh rotates the hash in place and may race validation.
SELECT g.id::text AS grant_id, g.account_id::text AS account, j.tenant_id::text AS tenant,
 g.kind, coalesce(nullif(c.name,''),g.name)::text AS client_name, coalesce(ws.enabled,true)::boolean AS enabled,
 ARRAY(SELECT s.control_space_id::text FROM knowledge_agent_grant_spaces s
       LEFT JOIN knowledge_fs_control_spaces d ON d.id=s.control_space_id AND d.tenant_id=s.tenant_id
       WHERE s.grant_id=g.id AND s.tenant_id=j.tenant_id
       ORDER BY d.created_at DESC NULLS LAST,s.control_space_id DESC)::text[] AS controls
FROM oauth_access_tokens k
JOIN oauth_grants g ON k.grant_id=g.id AND k.account_id=g.account_id
JOIN accounts a ON a.id=g.account_id AND a.status='active'
JOIN tenant_account_joins j ON j.account_id=a.id AND j.tenant_id=g.tenant_id
LEFT JOIN knowledge_agent_workspace_settings ws ON ws.tenant_id=j.tenant_id
LEFT JOIN oauth_clients c ON c.id=g.client_ref
WHERE k.id=sqlc.arg(token)::text::uuid AND k.token_hash=sqlc.arg(digest)::text
 AND k.revoked_at IS NULL AND k.expires_at>now() AND g.resource=sqlc.arg(resource)
 AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at>now());

-- name: ListKnowledgeGrants :many
WITH listed AS (
 SELECT g.* FROM oauth_grants g
 WHERE g.resource=ANY(sqlc.arg(resources)::text[]) AND g.revoked_at IS NULL
  AND (g.expires_at IS NULL OR g.expires_at>now())
  AND ((sqlc.arg(account)::text='' AND g.tenant_id=sqlc.arg(tenant)::text::uuid)
       OR g.account_id=nullif(sqlc.arg(account)::text,'')::uuid)
 ORDER BY g.created_at DESC,g.id DESC LIMIT 500
)
SELECT g.id::text AS id,g.kind,g.name,g.scope,g.created_at,g.expires_at,g.last_used_at,
 coalesce(g.token_hint,'')::text AS hint,coalesce(c.name,'')::text AS client_name,
 g.account_id::text AS account_id,coalesce(a.name,'')::text AS account_name,coalesce(a.email,'')::text AS email,
 ARRAY(SELECT s.control_space_id::text FROM knowledge_agent_grant_spaces s
       WHERE s.grant_id=g.id AND s.tenant_id=g.tenant_id ORDER BY s.control_space_id)::text[] AS controls
FROM listed g LEFT JOIN oauth_clients c ON c.id=g.client_ref LEFT JOIN accounts a ON a.id=g.account_id
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY g.created_at DESC,g.id DESC;

-- name: KnowledgeGrantOwner :one
SELECT g.account_id::text AS account,(g.expires_at IS NULL OR g.expires_at>now())::boolean AS live
FROM oauth_grants g WHERE g.id=sqlc.arg(grant_id)::text::uuid
 AND g.resource=ANY(sqlc.arg(resources)::text[]) AND g.tenant_id=sqlc.arg(tenant)::text::uuid
 AND g.revoked_at IS NULL;

-- name: CreateKnowledgeGrant :exec
INSERT INTO oauth_grants(id,account_id,tenant_id,kind,resource,name,scope,token_hint,expires_at)
VALUES (sqlc.arg(grant_id)::text::uuid,sqlc.arg(account)::text::uuid,sqlc.arg(tenant)::text::uuid,
 'personal',sqlc.arg(resource),sqlc.arg(name),'knowledge:read',sqlc.arg(hint)::text,sqlc.narg(expires_at));

-- name: ClearKnowledgeSelection :exec
DELETE FROM knowledge_agent_grant_spaces
WHERE grant_id=sqlc.arg(grant_id)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: SetKnowledgeAgentAccess :exec
INSERT INTO knowledge_agent_workspace_settings(tenant_id,enabled,updated_by_account_id)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(enabled),sqlc.arg(account)::text::uuid)
ON CONFLICT(tenant_id) DO UPDATE SET enabled=excluded.enabled,
 updated_by_account_id=excluded.updated_by_account_id,updated_at=now();
