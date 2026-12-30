-- name: EmailAccount :one
-- An exact address wins over the oldest normalized alias. Code delivery
-- always uses the stored address when a matching account exists.
SELECT id::text AS id,email,name,status,coalesce(interface_language,'')::text AS language
FROM accounts
WHERE email=sqlc.arg(email)::text OR normalized_email=sqlc.arg(normalized)::text
ORDER BY (email=sqlc.arg(email)::text) DESC,created_at,id LIMIT 1;

-- name: ResetAccountPassword :execrows
-- An email change between dispatch and redemption invalidates the proof.
UPDATE accounts SET password=sqlc.arg(digest)::text,password_salt=sqlc.arg(salt)::text,updated_at=now()
WHERE id=sqlc.arg(account)::text::uuid AND lower(email)=lower(sqlc.arg(email)::text);

-- name: AccountEmailByID :one
SELECT email FROM accounts WHERE id=sqlc.arg(account)::text::uuid;
