-- name: AgentCLIStatus :one
SELECT coalesce(g.difyctl_pat_id::text,'')::text AS token_id,
 CASE WHEN p.id IS NULL OR p.revoked_at IS NOT NULL THEN 'revoked'
      WHEN a.status IS DISTINCT FROM 'active' OR m.id IS NULL THEN 'access_issue'
      ELSE 'active' END::text AS health,
 coalesce(p.secret_last_four,'')::text AS suffix,p.last_used_at,
 coalesce(p.account_id=sqlc.arg(viewer)::text::uuid,false)::boolean AS is_owner,
 coalesce(a.name,'')::text AS issuer_name
FROM agents g
LEFT JOIN personal_access_tokens p ON p.id=g.difyctl_pat_id
LEFT JOIN accounts a ON a.id=p.account_id
LEFT JOIN tenant_account_joins m ON m.account_id=p.account_id AND m.tenant_id=g.tenant_id
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid AND g.status='active';

-- name: LockAgentCLI :one
SELECT g.name,g.status,coalesce(g.difyctl_pat_id::text,'')::text AS token_id
FROM agents g WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid FOR UPDATE;

-- name: BindAgentCLI :execrows
WITH revoke_old AS (
 UPDATE personal_access_tokens p SET revoked_at=timezone('UTC',now())
 WHERE p.id=nullif(sqlc.arg(previous)::text,'')::uuid AND p.revoked_at IS NULL
)
UPDATE agents g SET difyctl_pat_id=nullif(sqlc.arg(token_id)::text,'')::uuid,difyctl_pat_encrypted=nullif(sqlc.arg(ciphertext)::text,''),updated_at=now()
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid AND g.status='active'
 AND g.difyctl_pat_id IS NOT DISTINCT FROM nullif(sqlc.arg(previous)::text,'')::uuid;
