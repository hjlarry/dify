-- name: MCPKnowledgeSwitch :one
SELECT coalesce((SELECT enabled FROM knowledge_agent_workspace_settings
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid),true)::boolean AS enabled;

-- name: MCPKnowledgeChoices :many
-- The consent page needs only blocked IDs the user can see. Approvals
-- check exactly the requested IDs against the same membership predicates.
SELECT c.id::text AS id,coalesce(p.personal_agent_enabled,true)::boolean AS enabled
FROM knowledge_fs_control_spaces c
JOIN tenant_account_joins j ON j.tenant_id=c.tenant_id AND j.account_id=sqlc.arg(account)::text::uuid
JOIN accounts u ON u.id=j.account_id AND u.status='active'
LEFT JOIN knowledge_fs_external_access_policies p ON p.tenant_id=c.tenant_id AND p.control_space_id=c.id
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.state='active' AND c.knowledge_space_id IS NOT NULL
 AND ((sqlc.arg(blocked_only)::boolean AND p.personal_agent_enabled=false)
      OR c.id::text=ANY(sqlc.arg(control_ids)::text[]))
 AND (c.owner_account_id=j.account_id OR c.visibility='all_team_members'
  OR (c.visibility='partial_members' AND EXISTS (
    SELECT 1 FROM knowledge_fs_control_space_permissions g
    WHERE g.tenant_id=c.tenant_id AND g.control_space_id=c.id AND g.account_id=j.account_id
     AND g.status='active' AND g.role IN ('owner','editor','viewer'))))
ORDER BY c.id;

-- name: CountOtherMCPConnections :one
SELECT count(*) FROM oauth_grants
WHERE account_id=sqlc.arg(account)::text::uuid AND resource=ANY(sqlc.arg(resources)::text[])
 AND kind='oauth' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>now())
 AND (tenant_id IS DISTINCT FROM nullif(sqlc.arg(tenant)::text,'')::uuid
      OR client_ref IS DISTINCT FROM sqlc.arg(client_ref)::text::uuid);
