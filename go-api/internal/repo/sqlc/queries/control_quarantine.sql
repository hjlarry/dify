-- name: ReadControlQuarantine :one
SELECT disposition,row_version,coalesce(details->>'knowledge_space_id','')::text AS remote_id,
 coalesce(details->>'prefix','')::text AS legacy_prefix,coalesce(details->>'last4','')::text AS legacy_last4,
 (resolved_by_operator IS NOT DISTINCT FROM sqlc.arg(operator_name)::text
   AND resolved_by_account_id IS NOT DISTINCT FROM sqlc.arg(actor)::text::uuid
   AND evidence::jsonb IS NOT DISTINCT FROM sqlc.arg(evidence)::jsonb
   AND resolved_at IS NOT DISTINCT FROM sqlc.arg(stamp)::timestamp)::boolean AS identical
FROM knowledge_fs_migration_quarantine
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid
 AND source_kind=sqlc.arg(kind) AND source_id=sqlc.arg(source) FOR UPDATE;

-- name: VerifyControlRotation :one
SELECT k.id::text FROM knowledge_fs_api_credentials k
JOIN knowledge_fs_control_spaces c ON c.id=k.control_space_id AND c.tenant_id=k.tenant_id
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(control)::text::uuid
 AND c.state='active' AND c.knowledge_space_id=sqlc.arg(remote)::text::uuid
 AND k.id=sqlc.arg(credential)::text::uuid AND k.revision=sqlc.arg(revision) AND k.status='active'
 AND (k.expires_at IS NULL OR k.expires_at>sqlc.arg(stamp)::timestamp)
 AND (k.credential_prefix<>sqlc.arg(legacy_prefix) OR k.credential_last4<>sqlc.arg(legacy_last4))
FOR SHARE OF c,k;

-- name: ResolveControlQuarantine :execrows
UPDATE knowledge_fs_migration_quarantine SET disposition='resolved',resolved_by_operator=sqlc.arg(operator_name)::text,
 resolved_by_account_id=sqlc.arg(actor)::text::uuid,evidence=sqlc.arg(evidence)::json,resolved_at=sqlc.arg(stamp)::timestamp,
 row_version=row_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid
 AND source_kind=sqlc.arg(kind) AND source_id=sqlc.arg(source) AND row_version=sqlc.arg(version)
 AND disposition=sqlc.arg(disposition);
