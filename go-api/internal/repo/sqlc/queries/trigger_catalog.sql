-- name: VisibleTriggerSubscriptions :many
SELECT c.id::text AS id, c.tenant_id::text AS tenant, c.provider_id, c.name, c.user_id::text AS owner_id,
       c.endpoint_id, c.credential_type, c.expires_at, c.credential_expires_at, c.visibility,
       c.credentials::text AS credentials, c.properties::text AS properties, c.parameters::text AS parameters,
       (SELECT count(DISTINCT b.app_id) FROM workflow_plugin_triggers b
        WHERE b.tenant_id=c.tenant_id AND b.subscription_id=c.id::text)::bigint AS workflows
FROM trigger_subscriptions c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
  AND (sqlc.arg(provider)::text='' OR c.provider_id=sqlc.arg(provider)::text)
  AND (sqlc.arg(subscription)::text='' OR c.id::text=sqlc.arg(subscription)::text)
  AND (c.visibility='all_team_members' OR c.user_id::text=sqlc.arg(actor)::text
       OR (c.visibility='partial_members' AND EXISTS (
          SELECT 1 FROM credential_permissions p WHERE p.tenant_id=c.tenant_id AND p.credential_id=c.id
          AND p.credential_type='trigger_subscription' AND p.account_id::text=sqlc.arg(actor)::text AND p.has_permission)))
ORDER BY c.created_at DESC, c.id;

-- name: CountTriggerSubscriptions :one
SELECT count(*) FROM trigger_subscriptions
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND provider_id=sqlc.arg(provider)::text;

-- name: AddTriggerSubscription :exec
INSERT INTO trigger_subscriptions(
 id, tenant_id, user_id, provider_id, name, endpoint_id, parameters, properties, credentials,
 credential_type, credential_expires_at, expires_at, visibility
) VALUES (
 sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(actor)::text::uuid,sqlc.arg(provider),
 sqlc.arg(name),sqlc.arg(endpoint),sqlc.arg(parameters)::text::json,sqlc.arg(properties)::text::json,
 sqlc.arg(credentials)::text::json,sqlc.arg(kind),sqlc.arg(credential_expires_at),sqlc.arg(expires_at),'all_team_members'
);

-- name: LockTriggerSubscription :one
SELECT id::text AS id FROM trigger_subscriptions
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid FOR UPDATE;

-- name: ChangeTriggerSubscription :execrows
UPDATE trigger_subscriptions SET name=sqlc.arg(name),parameters=sqlc.arg(parameters)::text::json,
 properties=sqlc.arg(properties)::text::json,credentials=sqlc.arg(credentials)::text::json,
 credential_expires_at=sqlc.arg(credential_expires_at),expires_at=sqlc.arg(expires_at),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid;

-- name: RemoveTriggerBindings :exec
DELETE FROM workflow_plugin_triggers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND subscription_id=sqlc.arg(id)::text;

-- name: RemoveTriggerSubscription :execrows
DELETE FROM trigger_subscriptions
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(id)::text::uuid;
