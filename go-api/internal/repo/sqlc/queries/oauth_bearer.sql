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

-- Refresh and revocation also lock the grant before the bearer. A second
-- request can have observed the old timestamp before waiting for those locks.
-- Recheck the window on the locked row. A valid recent use is still a success.
-- name: TouchOAuthBearer :one
WITH live_grant AS (
 SELECT g.id FROM oauth_grants g
 WHERE g.id=nullif(sqlc.arg(grant_id)::text,'')::uuid AND g.account_id=nullif(sqlc.arg(account)::text,'')::uuid
 AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at>now()) FOR UPDATE
), live_bearer AS (
 SELECT k.id,k.last_used_at FROM oauth_access_tokens k
 WHERE k.id=sqlc.arg(token)::text::uuid AND k.token_hash=sqlc.arg(digest)
 AND k.account_id IS NOT DISTINCT FROM nullif(sqlc.arg(account)::text,'')::uuid
 AND k.revoked_at IS NULL AND k.expires_at>now()
 AND ((k.grant_id IS NULL AND sqlc.arg(grant_id)::text='') OR k.grant_id IN (SELECT id FROM live_grant))
 FOR UPDATE
), touched AS (
 UPDATE oauth_access_tokens k SET last_used_at=now() FROM live_bearer b
 WHERE k.id=b.id AND (b.last_used_at IS NULL OR b.last_used_at<=now()-interval '300 seconds')
 RETURNING k.grant_id
), touched_grant AS (
 UPDATE oauth_grants g SET last_used_at=now() FROM touched t WHERE g.id=t.grant_id
)
SELECT EXISTS(SELECT FROM live_bearer)::boolean AS valid;
