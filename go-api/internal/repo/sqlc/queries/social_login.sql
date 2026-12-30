-- name: SocialAccount :one
SELECT a.id::text AS account,a.email,a.name,a.status FROM account_integrates i
JOIN accounts a ON a.id=i.account_id
WHERE i.provider=sqlc.arg(provider) AND i.open_id=sqlc.arg(subject);

-- name: LinkSocialAccount :execrows
INSERT INTO account_integrates(id,account_id,provider,open_id,encrypted_token)
SELECT sqlc.arg(id)::text::uuid,a.id,sqlc.arg(provider),sqlc.arg(subject),''
FROM accounts a WHERE a.id=sqlc.arg(account)::text::uuid AND a.email=sqlc.arg(email)
 AND a.status IN ('uninitialized','pending','active')
ON CONFLICT (account_id,provider) DO UPDATE
SET open_id=excluded.open_id,encrypted_token='',updated_at=now();
