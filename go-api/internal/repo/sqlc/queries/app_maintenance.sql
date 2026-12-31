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
