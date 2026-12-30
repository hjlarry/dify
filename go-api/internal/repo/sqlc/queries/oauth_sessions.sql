-- name: CountOAuthSessions :one
SELECT count(*) FROM oauth_access_tokens
WHERE account_id=sqlc.arg(account)::text::uuid AND revoked_at IS NULL AND token_hash IS NOT NULL AND expires_at>now();

-- name: ListOAuthSessions :many
SELECT id::text AS id, prefix,client_id,device_label,created_at,last_used_at,expires_at
FROM oauth_access_tokens
WHERE account_id=sqlc.arg(account)::text::uuid AND revoked_at IS NULL AND token_hash IS NOT NULL AND expires_at>now()
ORDER BY created_at DESC,id DESC LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint;

-- name: SessionGrantID :one
SELECT coalesce(grant_id::text,'')::text AS grant_id FROM oauth_access_tokens
WHERE account_id=sqlc.arg(account)::text::uuid AND id=sqlc.arg(token)::text::uuid;

-- name: LockOAuthGrant :one
SELECT id::text AS id FROM oauth_grants
WHERE id=sqlc.arg(grant_id)::text::uuid AND account_id=sqlc.arg(account)::text::uuid FOR UPDATE;

-- name: LockOAuthSession :one
SELECT coalesce(token_hash,'')::text AS digest FROM oauth_access_tokens
WHERE id=sqlc.arg(token)::text::uuid AND account_id=sqlc.arg(account)::text::uuid
AND grant_id IS NOT DISTINCT FROM nullif(sqlc.arg(grant_id)::text,'')::uuid FOR UPDATE;

-- name: RevokeOAuthGrant :exec
UPDATE oauth_grants SET revoked_at=now()
WHERE id=sqlc.arg(grant_id)::text::uuid AND account_id=sqlc.arg(account)::text::uuid AND revoked_at IS NULL;

-- name: RevokeOAuthGrantTokens :exec
UPDATE oauth_access_tokens SET revoked_at=now(),token_hash=NULL
WHERE grant_id=sqlc.arg(grant_id)::text::uuid AND account_id=sqlc.arg(account)::text::uuid AND revoked_at IS NULL;

-- name: DeleteGrantRefreshTokens :exec
DELETE FROM oauth_refresh_tokens WHERE grant_id=sqlc.arg(grant_id)::text::uuid;

-- name: RevokeOAuthDevice :exec
UPDATE oauth_access_tokens SET revoked_at=now(),token_hash=NULL
WHERE id=sqlc.arg(token)::text::uuid AND account_id=sqlc.arg(account)::text::uuid
AND revoked_at IS NULL AND grant_id IS NULL;

-- name: MCPConnections :many
SELECT id::text AS id, name, coalesce(tenant_id::text,'')::text AS workspace,
       scope, created_at, expires_at, last_used_at FROM oauth_grants
WHERE account_id=sqlc.arg(account)::text::uuid AND resource=ANY(sqlc.arg(resources)::text[])
  AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>now())
ORDER BY created_at DESC,id DESC LIMIT 500;

-- name: LockMCPConnection :one
SELECT id::text AS id FROM oauth_grants
WHERE id=sqlc.arg(grant_id)::text::uuid AND account_id=sqlc.arg(account)::text::uuid
  AND resource=ANY(sqlc.arg(resources)::text[]) AND revoked_at IS NULL
FOR UPDATE;

-- name: OAuthGrantDigests :many
SELECT coalesce(token_hash,'')::text AS digest FROM oauth_access_tokens
WHERE grant_id=sqlc.arg(grant_id)::text::uuid AND token_hash IS NOT NULL;

-- name: DeleteExpiredOAuthSessions :execrows
DELETE FROM oauth_access_tokens o WHERE o.id IN (
 SELECT t.id FROM oauth_access_tokens t
 WHERE t.revoked_at<sqlc.arg(cutoff)::timestamptz
 OR (t.revoked_at IS NULL AND t.expires_at<sqlc.arg(cutoff)::timestamptz)
 ORDER BY t.id LIMIT 500 FOR UPDATE SKIP LOCKED
);
