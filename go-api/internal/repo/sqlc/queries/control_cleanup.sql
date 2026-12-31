-- name: CleanupAuthorizationStatus :one
SELECT to_jsonb(a) AS evidence,l.irreversible_cleanup_at FROM knowledge_fs_cleanup_authorizations a
JOIN knowledge_fs_workspace_cutover_ledgers l ON l.id=a.ledger_id AND l.tenant_id=a.tenant_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.request_id=sqlc.arg(request)::text::uuid;
