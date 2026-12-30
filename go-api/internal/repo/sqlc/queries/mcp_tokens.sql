-- name: LockMCPAuthorizingAccount :one
SELECT a.email,coalesce(t.name,'')::text AS workspace,
 (a.status='active' AND (nullif(sqlc.arg(tenant)::text,'') IS NULL OR EXISTS(
   SELECT 1 FROM tenant_account_joins j WHERE j.tenant_id=t.id AND j.account_id=a.id)))::boolean AS active
FROM accounts a LEFT JOIN tenants t ON t.id=nullif(sqlc.arg(tenant)::text,'')::uuid
WHERE a.id=sqlc.arg(account)::text::uuid FOR UPDATE OF a;

-- name: TouchMCPClient :execrows
UPDATE oauth_clients SET last_used_at=now()
WHERE id=sqlc.arg(client_ref)::text::uuid AND client_id=sqlc.arg(client_id);

-- name: LockReplacedMCPGrants :many
SELECT id::text AS id FROM oauth_grants
WHERE resource=ANY(sqlc.arg(resources)::text[]) AND account_id=sqlc.arg(account)::text::uuid
 AND tenant_id IS NOT DISTINCT FROM nullif(sqlc.arg(tenant)::text,'')::uuid
 AND client_ref=sqlc.arg(client_ref)::text::uuid AND revoked_at IS NULL
ORDER BY id FOR UPDATE;

-- name: CreateMCPGrant :exec
INSERT INTO oauth_grants(id,tenant_id,account_id,resource,kind,name,scope,client_ref,expires_at)
VALUES(sqlc.arg(grant_id)::text::uuid,nullif(sqlc.arg(tenant)::text,'')::uuid,
 sqlc.arg(account)::text::uuid,sqlc.arg(resource),'oauth',sqlc.arg(name),sqlc.arg(scope),
 sqlc.arg(client_ref)::text::uuid,sqlc.arg(expires_at));

-- name: AddMCPKnowledgeSpaces :exec
INSERT INTO knowledge_agent_grant_spaces(grant_id,control_space_id,tenant_id)
SELECT sqlc.arg(grant_id)::text::uuid,x::uuid,sqlc.arg(tenant)::text::uuid
FROM unnest(sqlc.arg(control_ids)::text[]) AS x;

-- name: CreateMCPBearer :exec
INSERT INTO oauth_access_tokens(id,subject_email,subject_issuer,account_id,client_id,prefix,
 device_label,token_hash,expires_at,grant_id)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(email),'dify:account',sqlc.arg(account)::text::uuid,
 sqlc.arg(client_id),'dfoa_',sqlc.arg(label),sqlc.arg(digest)::text,sqlc.arg(expires_at),sqlc.arg(grant_id)::text::uuid);

-- name: CreateMCPRefresh :exec
INSERT INTO oauth_refresh_tokens(id,grant_id,token_hash,expires_at)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(grant_id)::text::uuid,sqlc.arg(digest),sqlc.arg(expires_at));

-- name: FindMCPTokenGrant :one
SELECT grant_id::text AS id FROM (
 SELECT grant_id,0 AS priority FROM oauth_access_tokens WHERE token_hash=sqlc.arg(digest)::text AND grant_id IS NOT NULL
 UNION ALL
 SELECT grant_id,1 AS priority FROM oauth_refresh_tokens WHERE token_hash=sqlc.arg(digest)::text
) AS matches ORDER BY priority LIMIT 1;

-- name: LockMCPGrant :one
SELECT g.id::text AS id,g.account_id::text AS account,g.resource,g.scope,g.name,a.email,coalesce(t.name,'')::text AS workspace,coalesce(c.client_id,'')::text AS client,
  coalesce(g.tenant_id::text,'')::text AS tenant,
  (a.status='active' AND (g.tenant_id IS NULL OR EXISTS (
     SELECT 1 FROM tenant_account_joins j WHERE j.tenant_id=g.tenant_id AND j.account_id=g.account_id)))::boolean AS active
FROM oauth_grants g JOIN accounts a ON a.id=g.account_id LEFT JOIN oauth_clients c ON c.id=g.client_ref LEFT JOIN tenants t ON t.id=g.tenant_id
WHERE g.id=sqlc.arg(grant_id)::text::uuid AND g.revoked_at IS NULL FOR UPDATE OF g;

-- name: MCPRefreshGrant :one
SELECT g.id::text AS id,g.resource FROM oauth_refresh_tokens r JOIN oauth_grants g ON g.id=r.grant_id
WHERE r.token_hash=sqlc.arg(digest);

-- name: LockMCPRefresh :one
SELECT (expires_at<=now())::boolean AS expired,(rotated_at IS NOT NULL)::boolean AS used FROM oauth_refresh_tokens
WHERE grant_id=sqlc.arg(grant_id)::text::uuid AND token_hash=sqlc.arg(digest) FOR UPDATE;

-- name: MarkMCPRefreshUsed :exec
UPDATE oauth_refresh_tokens SET rotated_at=now()
WHERE grant_id=sqlc.arg(grant_id)::text::uuid AND token_hash=sqlc.arg(digest);

-- name: LockMCPBearer :one
SELECT id::text AS id,coalesce(token_hash,'')::text AS digest FROM oauth_access_tokens
WHERE grant_id=sqlc.arg(grant_id)::text::uuid ORDER BY created_at DESC LIMIT 1 FOR UPDATE;

-- name: RotateMCPBearer :exec
UPDATE oauth_access_tokens SET token_hash=sqlc.arg(digest)::text,expires_at=sqlc.arg(expires_at),revoked_at=NULL
WHERE id=sqlc.arg(id)::text::uuid;

-- name: ExtendMCPGrant :exec
UPDATE oauth_grants SET expires_at=sqlc.arg(expires_at) WHERE id=sqlc.arg(grant_id)::text::uuid;

-- name: PurgeExpiredMCPRefresh :exec
DELETE FROM oauth_refresh_tokens WHERE grant_id=sqlc.arg(grant_id)::text::uuid AND expires_at<now();
