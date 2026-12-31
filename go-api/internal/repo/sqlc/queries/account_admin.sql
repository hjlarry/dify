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
