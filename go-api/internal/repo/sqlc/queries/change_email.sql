-- name: AccountEmailInUse :one
SELECT EXISTS(SELECT FROM accounts
WHERE (sqlc.arg(reject_same)::boolean AND id=sqlc.arg(account)::text::uuid AND lower(email)=sqlc.arg(email)::text)
   OR (id<>sqlc.arg(account)::text::uuid AND (email=sqlc.arg(email)::text
       OR normalized_email=sqlc.arg(normalized)::text
       OR (normalized_email IS NULL AND lower(email)=sqlc.arg(email)::text))));

-- name: ChangeAccountEmail :exec
UPDATE accounts SET email=sqlc.arg(email)::text,normalized_email=sqlc.arg(normalized)::text,updated_at=now()
WHERE id=sqlc.arg(account)::text::uuid;

-- name: UnbindAccountIntegrations :exec
DELETE FROM account_integrates WHERE account_id=sqlc.arg(account)::text::uuid;

-- name: AccountIntegrations :many
SELECT provider,created_at FROM account_integrates
WHERE account_id=sqlc.arg(account)::text::uuid AND provider IN ('github','google');
