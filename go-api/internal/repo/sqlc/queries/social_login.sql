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

-- name: CompleteSocialLogin :execrows
-- A link may have been replaced while OAuth workspace provisioning ran.
-- Recheck the binding before issuing any session for this subject.
UPDATE accounts a SET last_login_at=now(),last_login_ip=sqlc.arg(ip)::text,updated_at=now(),
  initialized_at=CASE WHEN sqlc.arg(initialize)::boolean AND status IN ('pending','uninitialized')
                    THEN now() ELSE initialized_at END,
  status=CASE WHEN status='pending' OR sqlc.arg(initialize)::boolean THEN 'active' ELSE status END
WHERE a.id=sqlc.arg(account)::text::uuid AND a.email=sqlc.arg(email) AND a.status IN ('pending','uninitialized','active')
 AND EXISTS(SELECT 1 FROM account_integrates i WHERE i.account_id=a.id AND i.provider=sqlc.arg(provider)
             AND i.open_id=sqlc.arg(subject));

-- name: RecordEndUserHandoff :exec
UPDATE accounts SET be_end_user_at=now()
WHERE id=sqlc.arg(account)::text::uuid AND status IN ('active','uninitialized')
  AND (be_end_user_at IS NULL OR be_end_user_at>now());
