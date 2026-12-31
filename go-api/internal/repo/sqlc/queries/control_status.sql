-- name: ControlStatus :one
-- A single statement observes the evidence and the ledger at the same version.
SELECT to_jsonb(l) AS ledger,
    coalesce((SELECT jsonb_agg(to_jsonb(i) ORDER BY i.created_at,i.id)
        FROM knowledge_fs_migration_issues i WHERE i.tenant_id=l.tenant_id AND i.ledger_id=l.id),'[]'::jsonb)::jsonb AS issues,
    coalesce((SELECT jsonb_agg(to_jsonb(q) ORDER BY q.created_at,q.id)
        FROM knowledge_fs_migration_quarantine q WHERE q.tenant_id=l.tenant_id AND q.ledger_id=l.id),'[]'::jsonb)::jsonb AS quarantine,
    coalesce((SELECT jsonb_agg(to_jsonb(d) ORDER BY d.created_at,d.id)
        FROM knowledge_fs_shadow_authorization_diffs d WHERE d.tenant_id=l.tenant_id AND d.ledger_id=l.id),'[]'::jsonb)::jsonb AS diffs,
    coalesce((SELECT jsonb_agg(to_jsonb(o) ORDER BY o.observed_at,o.evidence_digest)
        FROM knowledge_fs_shadow_authorization_observations o WHERE o.tenant_id=l.tenant_id AND o.ledger_id=l.id),'[]'::jsonb)::jsonb AS observations
FROM knowledge_fs_workspace_cutover_ledgers l WHERE l.tenant_id=sqlc.arg(tenant)::text::uuid;
