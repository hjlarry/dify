-- No positive cache for grant-bound logins. Every verification checks the
-- current grant, resource audience and expiration together with its bearer.
-- name: FindOAuthBearer :one
SELECT k.id::text AS id,k.prefix,k.created_at,k.expires_at,k.client_id,k.subject_email,
    coalesce(k.subject_issuer,'')::text AS issuer, coalesce(k.account_id::text,'')::text AS account,
    coalesce(a.status,'')::text AS account_status,
    (k.expires_at<=now())::boolean AS expired,
    (k.last_used_at IS NULL OR k.last_used_at<=now()-interval '300 seconds')::boolean AS needs_touch,
    coalesce(k.grant_id::text,'')::text AS grant_id, coalesce(g.tenant_id::text,'')::text AS tenant,
    coalesce(g.resource,'')::text AS resource,coalesce(g.scope,'')::text AS scope
FROM oauth_access_tokens k
LEFT JOIN accounts a ON a.id=k.account_id
LEFT JOIN oauth_grants g ON g.id=k.grant_id AND g.account_id=k.account_id
    AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at>now())
WHERE k.token_hash=sqlc.arg(digest) AND k.revoked_at IS NULL;

-- name: ExpireOAuthBearer :exec
UPDATE oauth_access_tokens SET revoked_at=now(),token_hash=NULL
WHERE id=sqlc.arg(token)::text::uuid AND token_hash=sqlc.arg(digest) AND revoked_at IS NULL AND expires_at<=now();

-- Follow the same lock order as refresh and revocation: grant before bearer.
-- name: TouchOAuthGrant :execrows
UPDATE oauth_grants SET last_used_at=now()
WHERE id=sqlc.arg(grant_id)::text::uuid AND account_id=sqlc.arg(account)::text::uuid
AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>now());

-- name: TouchOAuthBearer :execrows
UPDATE oauth_access_tokens SET last_used_at=now()
WHERE id=sqlc.arg(token)::text::uuid AND token_hash=sqlc.arg(digest) AND revoked_at IS NULL AND expires_at>now();
