-- Exact verified address first. Historical SSO accounts may have duplicate
-- normalized addresses, so use the oldest such account as the fallback.
-- name: InviteAccount :one
SELECT a.id::text AS id,a.email,a.status,coalesce(a.interface_language,'')::text AS language,coalesce(j.role,'')::text AS role
FROM accounts a
LEFT JOIN tenant_account_joins j ON j.account_id=a.id AND j.tenant_id=sqlc.arg(tenant)::text::uuid
WHERE a.email=sqlc.arg(email)::text OR a.normalized_email=sqlc.arg(normalized)::text
ORDER BY (a.email=sqlc.arg(email)::text) DESC,a.created_at,a.id
LIMIT 1;

-- name: LockInviter :one
SELECT j.role, a.name AS inviter, t.name AS workspace
FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id JOIN tenants t ON t.id=j.tenant_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.account_id=sqlc.arg(actor)::text::uuid AND a.status='active'
FOR UPDATE OF j;

-- name: InsertInviteAccount :execrows
INSERT INTO accounts(id,email,normalized_email,name,interface_language,timezone,interface_theme,status,initialized_at)
VALUES(sqlc.arg(account)::text::uuid,sqlc.arg(email),sqlc.arg(normalized)::text,sqlc.arg(name),
       sqlc.arg(language)::text,sqlc.arg(zone)::text,'light','pending',CURRENT_TIMESTAMP)
ON CONFLICT DO NOTHING;
