-- name: LockControlLedger :one
SELECT * FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=sqlc.arg(tenant)::text::uuid FOR UPDATE;

-- name: ShadowObservationExists :one
SELECT EXISTS (SELECT 1 FROM knowledge_fs_shadow_authorization_observations WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND ledger_id=sqlc.arg(ledger)::text::uuid AND diff_key=sqlc.arg(diff_key) AND evidence_digest=sqlc.arg(digest))::boolean AS replayed;

-- name: LockShadowDifference :one
SELECT decision,observed_revision,row_version FROM knowledge_fs_shadow_authorization_diffs
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid AND diff_key=sqlc.arg(diff_key) FOR UPDATE;

-- name: CountShadowDifferences :one
SELECT count(*) FROM knowledge_fs_shadow_authorization_diffs
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid AND status='open';

-- name: AppendShadowObservation :execrows
WITH observation AS (
 INSERT INTO knowledge_fs_shadow_authorization_observations
 (tenant_id,ledger_id,diff_key,producer,control_space_id,principal,legacy_allowed,dify_allowed,decision,reason,observed_revision,observed_at,evidence_digest)
 VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(ledger)::text::uuid,sqlc.arg(diff_key),sqlc.arg(producer),
    nullif(sqlc.arg(control)::text,'')::uuid,sqlc.arg(principal),sqlc.narg(legacy)::boolean,sqlc.arg(allowed),sqlc.arg(decision),
    sqlc.arg(reason),sqlc.arg(revision)::json,sqlc.arg(stamp)::timestamp,sqlc.arg(digest))
 RETURNING *
)
INSERT INTO knowledge_fs_shadow_authorization_diffs AS d
 (tenant_id,ledger_id,diff_key,control_space_id,principal,legacy_allowed,dify_allowed,decision,reason,observed_revision,
  current_evidence_digest,last_observed_at,status,created_at)
SELECT tenant_id,ledger_id,diff_key,control_space_id,principal,legacy_allowed,dify_allowed,decision,reason,observed_revision,
 evidence_digest,observed_at,CASE WHEN decision='match' THEN 'resolved' ELSE 'open' END,clock_timestamp() AT TIME ZONE 'UTC'
FROM observation
ON CONFLICT(tenant_id,ledger_id,diff_key) DO UPDATE SET
 control_space_id=excluded.control_space_id,principal=excluded.principal,legacy_allowed=excluded.legacy_allowed,
 dify_allowed=excluded.dify_allowed,decision=excluded.decision,reason=excluded.reason,observed_revision=excluded.observed_revision,
 current_evidence_digest=excluded.current_evidence_digest,last_observed_at=excluded.last_observed_at,status='resolved',
 approved_by_account_id=NULL,approved_at=NULL,resolved_by_account_id=NULL,resolved_at=excluded.last_observed_at,
 row_version=d.row_version+1,updated_at=now()
WHERE d.row_version=sqlc.arg(prior_version)::bigint AND d.decision IN ('unknown','expanded') AND excluded.decision IN ('match','tightened');
