-- name: KnowledgeConnection :one
-- Recheck the token hash and live grant in the same snapshot as membership
-- and selections. Refresh rotates the hash in place and may race validation.
SELECT g.id::text AS grant_id, g.account_id::text AS account, j.tenant_id::text AS tenant,
 g.kind, coalesce(nullif(c.name,''),g.name)::text AS client_name, coalesce(ws.enabled,true)::boolean AS enabled,
 ARRAY(SELECT s.control_space_id::text FROM knowledge_agent_grant_spaces s
       WHERE s.grant_id=g.id AND s.tenant_id=j.tenant_id ORDER BY s.control_space_id)::text[] AS controls
FROM oauth_access_tokens k
JOIN oauth_grants g ON k.grant_id=g.id AND k.account_id=g.account_id
JOIN accounts a ON a.id=g.account_id AND a.status='active'
JOIN tenant_account_joins j ON j.account_id=a.id AND j.tenant_id=g.tenant_id
LEFT JOIN knowledge_agent_workspace_settings ws ON ws.tenant_id=j.tenant_id
LEFT JOIN oauth_clients c ON c.id=g.client_ref
WHERE k.id=sqlc.arg(token)::text::uuid AND k.token_hash=sqlc.arg(digest)::text
 AND k.revoked_at IS NULL AND k.expires_at>now() AND g.resource=sqlc.arg(resource)
 AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at>now());
