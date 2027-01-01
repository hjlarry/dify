-- name: EngineAccountTenant :one
-- Routing must not switch workspaces, take write locks or touch last-active.
SELECT j.tenant_id::text AS tenant
FROM tenant_account_joins j
JOIN tenants t ON t.id=j.tenant_id AND t.status='normal'
JOIN accounts a ON a.id=j.account_id AND a.status IN ('active','uninitialized')
WHERE j.account_id=sqlc.arg(account)::text::uuid
ORDER BY j.current DESC,j.id LIMIT 1;

-- name: EngineWebhookTenant :one
-- Only read ownership. The actual handler selects the published or draft graph.
SELECT h.tenant_id::text AS tenant FROM workflow_webhook_triggers h
JOIN apps a ON a.id=h.app_id AND a.tenant_id=h.tenant_id AND a.mode='workflow' AND a.status='normal'
WHERE h.webhook_id=sqlc.arg(webhook)::text;

-- name: EngineTriggerTenants :many
SELECT tenant_id::text AS tenant FROM trigger_subscriptions
WHERE endpoint_id=sqlc.arg(endpoint)::text LIMIT 2;
