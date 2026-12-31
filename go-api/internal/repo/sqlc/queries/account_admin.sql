-- name: AccountNormalizationPage :many
SELECT id::text AS id,email,coalesce(normalized_email,'')::text AS normalized,
 (normalized_email IS NULL)::boolean AS missing
FROM accounts WHERE (sqlc.arg(after_id)::text='' OR id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY id LIMIT sqlc.arg(batch_size)::int;

-- User activity timestamps must not advance on a repair. Protect a
-- concurrent change to the delivery address with an exact comparison.
-- name: RepairAccountNormalization :execrows
UPDATE accounts a SET normalized_email=x.value->>'normalized'
FROM jsonb_array_elements(sqlc.arg(changes)::jsonb) x
WHERE a.id=(x.value->>'id')::uuid AND a.email COLLATE "C"=(x.value->>'email');

-- name: DuplicateAccountEmails :many
SELECT coalesce(a.normalized_email,'')::text AS normalized,a.id::text AS id,a.email,a.status
FROM accounts a JOIN (
 SELECT normalized_email COLLATE "C" AS key FROM accounts WHERE normalized_email IS NOT NULL
 GROUP BY normalized_email COLLATE "C" HAVING count(*)>1
) d ON a.normalized_email COLLATE "C"=d.key
ORDER BY a.normalized_email COLLATE "C",a.created_at,a.id;

-- name: OperatorAccounts :many
-- An exact duplicate must fail the operator lookup. When only delivery
-- aliases exist the release uses the oldest matching account.
SELECT id::text AS id,email FROM accounts
WHERE email=sqlc.arg(email)::text OR normalized_email=sqlc.arg(normalized)::text
ORDER BY (email=sqlc.arg(email)::text) DESC,created_at,id LIMIT 2;

-- name: DeploymentKeyIdentity :many
SELECT coalesce(instance_id,'')::text AS instance_id,deployment_credential_key_ref
FROM dify_setups LIMIT 2;

-- name: BindDeploymentKey :exec
UPDATE dify_setups SET deployment_credential_key_ref=sqlc.arg(reference)::text
WHERE instance_id=sqlc.arg(instance_id)::text AND deployment_credential_key_ref IS NULL;

-- name: BuilderOriginReady :one
SELECT EXISTS (
 SELECT 1 FROM pg_catalog.pg_attribute a
 WHERE a.attrelid='public.accounts'::regclass AND a.attname='first_workspace_created_at'
 AND NOT a.attisdropped AND NOT a.attnotnull AND a.atttypid='timestamp without time zone'::regtype
)::boolean;

-- name: BuilderOriginUpperID :one
SELECT coalesce((SELECT a.id::text FROM accounts a ORDER BY a.id DESC LIMIT 1),'')::text;

-- name: BackfillBuilderOrigins :one
-- Each call is one committed page. Advance over accounts that must stay NULL.
WITH page AS MATERIALIZED (
 SELECT a.id,a.status,a.created_at,a.initialized_at FROM accounts a
 WHERE a.first_workspace_created_at IS NULL AND a.id<=sqlc.arg(upper_id)::text::uuid
 AND (sqlc.arg(after_id)::text='' OR a.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
 ORDER BY a.id LIMIT 1000
), origins AS (
 SELECT p.id,coalesce((SELECT min(t.created_at) FROM tenant_account_joins j JOIN tenants t ON t.id=j.tenant_id
   WHERE j.account_id=p.id AND j.role='owner'),
   CASE WHEN p.status='active' THEN coalesce(p.initialized_at,p.created_at) ELSE p.initialized_at END) AS origin
 FROM page p
), changed AS (
 UPDATE accounts a SET first_workspace_created_at=o.origin FROM origins o
 WHERE a.id=o.id AND a.first_workspace_created_at IS NULL AND o.origin IS NOT NULL RETURNING a.id
)
SELECT coalesce((SELECT id::text FROM page ORDER BY id DESC LIMIT 1),'')::text AS last_id,
 (SELECT count(*) FROM changed)::bigint AS updated;
