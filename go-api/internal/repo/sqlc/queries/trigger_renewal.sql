-- name: DueTriggerSubscriptions :many
SELECT tenant_id::text AS tenant,id::text AS subscription
FROM trigger_subscriptions
WHERE ((credential_expires_at<>-1 AND credential_expires_at<=sqlc.arg(credentials_due)::bigint)
    OR (expires_at<>-1 AND expires_at<=sqlc.arg(subscription_due)::bigint))
 AND (sqlc.arg(after_id)::text='' OR id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY id LIMIT sqlc.arg(batch)::int;

-- name: TriggerRenewalSnapshot :one
SELECT user_id::text AS owner_id,provider_id,endpoint_id,parameters::text AS parameters,
 properties::text AS properties,credentials::text AS credentials,credential_type,credential_expires_at,expires_at
FROM trigger_subscriptions
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(subscription)::text::uuid;

-- name: RenewTriggerCredentials :execrows
UPDATE trigger_subscriptions SET credentials=sqlc.arg(credentials)::text::json,
 credential_expires_at=sqlc.arg(expires),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(subscription)::text::uuid;

-- name: RenewTriggerProperties :execrows
UPDATE trigger_subscriptions SET properties=sqlc.arg(properties)::text::json,
 expires_at=sqlc.arg(expires),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(subscription)::text::uuid;
