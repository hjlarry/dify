-- name: LockTransferOwner :exec
SELECT pg_advisory_xact_lock(hashtextextended('file-transfer:' || sqlc.arg(owner_id)::text, 0));

-- name: RetireFileTransfers :many
-- Leave room for one incoming row. Expired records stay visible to cleanup
-- until their bytes have been removed, even if this request is interrupted.
WITH ranked AS (
    SELECT owned.id, row_number() OVER (ORDER BY (owned.expires_at > statement_timestamp()) DESC, owned.created_at DESC, owned.id DESC) AS pos
    FROM file_transfers owned WHERE owned.owner_id = sqlc.arg(owner_id)
)
UPDATE file_transfers f SET expires_at = least(f.expires_at, statement_timestamp()), updated_at = statement_timestamp()
FROM ranked r WHERE r.id = f.id AND (f.expires_at <= statement_timestamp() OR r.pos >= sqlc.arg(retain)::int)
RETURNING f.id::text AS transfer_id;

-- name: ReserveFileTransfer :one
INSERT INTO file_transfers (id, owner_id, token_digest, direction, folder, created_at, updated_at, expires_at)
SELECT sqlc.arg(transfer_id)::text::uuid, sqlc.arg(owner_id), sqlc.arg(token_digest), sqlc.arg(direction),
    sqlc.arg(folder), statement_timestamp(), statement_timestamp(), statement_timestamp() + sqlc.arg(ttl)::int * interval '1 second'
RETURNING created_at, expires_at;

-- name: LiveFileTransfer :one
SELECT id::text AS transfer_id, owner_id, token_digest, direction, folder, created_at, expires_at,
    coalesce(name,'')::text AS file_name, coalesce(mime_type,'')::text AS media,
    coalesce(size,0)::bigint AS file_size, coalesce(sha256,'')::text AS digest, received_at
FROM file_transfers WHERE id = sqlc.arg(transfer_id)::text::uuid AND expires_at > statement_timestamp();

-- name: ClaimFileTransfer :execrows
UPDATE file_transfers SET name = sqlc.arg(file_name)::text, mime_type = sqlc.arg(media)::text, size = sqlc.arg(file_size)::bigint,
    sha256 = sqlc.arg(digest)::text, received_at = statement_timestamp(), updated_at = statement_timestamp()
WHERE id = sqlc.arg(transfer_id)::text::uuid AND token_digest = sqlc.arg(token_digest)
    AND received_at IS NULL AND expires_at > statement_timestamp();

-- name: ReleaseFileTransfer :exec
UPDATE file_transfers SET expires_at = CASE WHEN direction='out' THEN least(expires_at,statement_timestamp()) ELSE expires_at END,
    name = NULL, mime_type = NULL, size = NULL, sha256 = NULL, received_at = NULL, updated_at = statement_timestamp()
WHERE id = sqlc.arg(transfer_id)::text::uuid AND sha256 = sqlc.arg(digest)::text AND token_digest = sqlc.arg(token_digest);

-- name: ExpiredFileTransfers :many
SELECT id::text AS transfer_id FROM file_transfers WHERE expires_at <= statement_timestamp()
ORDER BY expires_at, id LIMIT sqlc.arg(batch_size)::int;

-- name: DeleteExpiredFileTransfer :exec
DELETE FROM file_transfers WHERE id = sqlc.arg(transfer_id)::text::uuid AND expires_at <= statement_timestamp();

-- name: ExistingFileTransfers :many
SELECT id::text AS transfer_id FROM file_transfers WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]);
