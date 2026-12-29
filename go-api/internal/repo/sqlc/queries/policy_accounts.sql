-- name: PolicyMemberProfiles :many
SELECT a.id::text AS id, a.name, a.email, coalesce(a.avatar,'')::text AS avatar
FROM tenant_account_joins j JOIN accounts a ON a.id = j.account_id
WHERE j.tenant_id = sqlc.arg(tenant)::text::uuid AND a.id = ANY(sqlc.arg(accounts)::text[]::uuid[]);

-- name: PolicyResourceMaintainer :one
SELECT coalesce(CASE sqlc.arg(kind)::text
 WHEN 'app' THEN (SELECT maintainer FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(resource)::text::uuid)
 WHEN 'dataset' THEN (SELECT maintainer FROM datasets WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(resource)::text::uuid)
END::text, '')::text AS maintainer;
