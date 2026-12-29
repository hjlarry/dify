-- Exact verified address first. Historical SSO accounts may have duplicate
-- normalized addresses, so use the oldest such account as the fallback.
-- name: InviteAccount :one
SELECT a.id::text AS id,a.email,a.status,coalesce(a.interface_language,'')::text AS language,coalesce(j.role,'')::text AS role
FROM accounts a
LEFT JOIN tenant_account_joins j ON j.account_id=a.id AND j.tenant_id=sqlc.arg(tenant)::text::uuid
WHERE a.email=sqlc.arg(email)::text OR a.normalized_email=sqlc.arg(normalized)::text
ORDER BY (a.email=sqlc.arg(email)::text) DESC,a.created_at,a.id
LIMIT 1;
