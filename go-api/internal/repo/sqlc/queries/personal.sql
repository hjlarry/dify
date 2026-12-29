-- name: LockPersonalCredential :one
SELECT t.account_id::text AS account,t.secret_digest,t.resource_scope_mode,t.workspace_scope_mode
FROM personal_access_tokens t JOIN accounts a ON a.id=t.account_id
WHERE t.id=sqlc.arg(token)::text::uuid AND t.revoked_at IS NULL AND a.status='active'
 AND (t.expires_at IS NULL OR t.expires_at>timezone('UTC',clock_timestamp()))
FOR UPDATE OF t;

-- name: TouchPersonalCredential :execrows
UPDATE personal_access_tokens SET last_used_at=greatest(last_used_at,timezone('UTC',clock_timestamp()))
WHERE id=sqlc.arg(token)::text::uuid AND account_id=sqlc.arg(account)::text::uuid
 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>timezone('UTC',clock_timestamp()));

-- name: PersonalGrantRows :many
WITH owned AS (
 SELECT id FROM personal_access_tokens WHERE id=sqlc.arg(token)::text::uuid
 AND account_id=sqlc.arg(account)::text::uuid AND revoked_at IS NULL
)
SELECT r.resource_type::text AS kind,r.resource_id::text AS resource,r.workspace_id::text AS tenant
FROM personal_access_token_resources r JOIN owned t ON t.id=r.token_id
UNION ALL
SELECT ''::text,''::text,w.workspace_id::text
FROM personal_access_token_workspaces w JOIN owned t ON t.id=w.token_id;
