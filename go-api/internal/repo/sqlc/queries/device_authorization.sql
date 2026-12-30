-- Device tokens alone can rotate in place. A grant-backed token may
-- share the client name and label but belongs to a separate lifecycle.
-- name: LockDeviceToken :one
SELECT id::text AS id,subject_email,coalesce(subject_issuer,'')::text AS issuer,
       coalesce(account_id::text,'')::text AS account,prefix,coalesce(token_hash,'')::text AS digest,
       expires_at,created_at,last_used_at,revoked_at
FROM oauth_access_tokens
WHERE subject_email=sqlc.arg(email) AND subject_issuer=sqlc.arg(issuer)
  AND client_id=sqlc.arg(client) AND device_label=sqlc.arg(label) AND grant_id IS NULL
ORDER BY (revoked_at IS NOT NULL),created_at DESC,id DESC
LIMIT 1 FOR UPDATE;

-- name: InsertDeviceToken :exec
INSERT INTO oauth_access_tokens
 (id,subject_email,subject_issuer,account_id,client_id,device_label,prefix,token_hash,expires_at,created_at)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(email),sqlc.arg(issuer)::text,nullif(sqlc.arg(account)::text,'')::uuid,
 sqlc.arg(client),sqlc.arg(label),sqlc.arg(prefix),sqlc.arg(digest)::text,sqlc.arg(expires),sqlc.arg(created));

-- name: ReplaceDeviceToken :execrows
UPDATE oauth_access_tokens
SET id=sqlc.arg(id)::text::uuid,subject_email=sqlc.arg(email),subject_issuer=sqlc.arg(issuer)::text,
    account_id=nullif(sqlc.arg(account)::text,'')::uuid,prefix=sqlc.arg(prefix),token_hash=nullif(sqlc.arg(digest)::text,''),
    expires_at=sqlc.arg(expires),created_at=sqlc.arg(created),last_used_at=sqlc.narg(last_used),revoked_at=sqlc.narg(revoked)
WHERE id=sqlc.arg(current_id)::text::uuid AND grant_id IS NULL
  AND (NOT sqlc.arg(rollback_only)::boolean OR (revoked_at IS NULL AND token_hash=sqlc.arg(expected_hash)::text));

-- name: UndoDeviceInsert :execrows
DELETE FROM oauth_access_tokens
WHERE id=sqlc.arg(id)::text::uuid AND grant_id IS NULL AND revoked_at IS NULL AND token_hash=sqlc.arg(digest)::text;

-- name: DeviceTokenLive :one
SELECT EXISTS(SELECT 1 FROM oauth_access_tokens WHERE id=sqlc.arg(id)::text::uuid
 AND grant_id IS NULL AND token_hash=sqlc.arg(digest)::text AND revoked_at IS NULL AND expires_at>CURRENT_TIMESTAMP)::boolean;

-- name: ActiveDeviceEmail :one
SELECT EXISTS(SELECT 1 FROM accounts WHERE status='active' AND lower(email)=sqlc.arg(email)::text)::boolean;
