-- name: MissingAppSites :many
SELECT a.id::text AS app,a.tenant_id::text AS tenant FROM apps a
WHERE (sqlc.arg(after_id)::text='' OR a.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
 AND a.mode IN ('chat','agent-chat','advanced-chat','workflow','agent')
 AND NOT EXISTS(SELECT 1 FROM sites s WHERE s.app_id=a.id)
 AND NOT EXISTS(SELECT 1 FROM go_hidden_agent_apps h WHERE h.tenant_id=a.tenant_id AND h.app_id=a.id)
ORDER BY a.id LIMIT 1000;

-- name: SiteRepairMember :one
SELECT u.id::text AS account FROM tenants t
JOIN tenant_account_joins j ON j.tenant_id=t.id
JOIN accounts u ON u.id=j.account_id
WHERE t.id=sqlc.arg(tenant)::text::uuid
 AND NOT EXISTS(SELECT 1 FROM sites s WHERE s.app_id=sqlc.arg(app)::text::uuid)
ORDER BY (j.role='owner') DESC,j.created_at,j.id LIMIT 1;

-- name: ConvertLegacyAgentBatch :one
-- The operator command in 1.21.1 matches old serialized text, including
-- its key order and whitespace. Do not interpret it as a JSON predicate.
WITH candidates AS (
 SELECT a.id FROM apps a
 JOIN app_model_configs m ON m.id=a.app_model_config_id AND m.app_id=a.id
 WHERE a.mode='chat'
 AND (m.agent_mode LIKE '%"strategy": "function_call"%' OR m.agent_mode LIKE '%"strategy": "react"%')
 AND (m.agent_mode LIKE '{"enabled": true%' OR m.agent_mode LIKE '{"max_iteration": %')
 ORDER BY a.created_at DESC,a.id LIMIT 1000
 FOR UPDATE OF a,m
), converted AS (
 UPDATE apps a SET mode='agent-chat' FROM candidates c WHERE a.id=c.id AND a.mode='chat'
 RETURNING a.id
), history AS (
 UPDATE conversations c SET mode='agent-chat' FROM converted a WHERE c.app_id=a.id
 RETURNING c.id
)
SELECT (SELECT count(*) FROM converted)::bigint AS apps,
       (SELECT count(*) FROM history)::bigint AS conversations;
