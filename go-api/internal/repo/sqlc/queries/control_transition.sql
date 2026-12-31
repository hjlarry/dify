-- name: ActiveCutoverAnchor :one
SELECT id::text FROM knowledge_fs_control_spaces
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND state='active' AND knowledge_space_id IS NOT NULL
 AND (sqlc.arg(anchor)::text='' OR id=nullif(sqlc.arg(anchor)::text,'')::uuid)
ORDER BY created_at,id LIMIT 1 FOR UPDATE;

-- name: ControlGatesOpen :one
SELECT (
 EXISTS(SELECT 1 FROM knowledge_fs_migration_issues
   WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid AND status='open')
 OR EXISTS(SELECT 1 FROM knowledge_fs_shadow_authorization_diffs
   WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid AND status='open')
 OR EXISTS(SELECT 1 FROM knowledge_fs_migration_quarantine
   WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid
   AND disposition<>'resolved' AND source_kind IN ('control_space','legacy_api_key','task','orphan_resource'))
)::boolean AS blocked;
