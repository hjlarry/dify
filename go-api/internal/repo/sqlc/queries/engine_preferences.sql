-- name: WorkspaceEngine :one
SELECT engine FROM go_tenant_engine_preferences WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: SetWorkspaceEngine :execrows
-- Re-check membership and the active workspace at the point of mutation.
INSERT INTO go_tenant_engine_preferences (tenant_id, engine, updated_by)
SELECT j.tenant_id, sqlc.arg(engine)::text, j.account_id
FROM tenant_account_joins j
JOIN tenants t ON t.id=j.tenant_id AND t.status='normal'
JOIN accounts a ON a.id=j.account_id AND a.status='active'
WHERE j.account_id=sqlc.arg(account)::text::uuid AND j.tenant_id=sqlc.arg(tenant)::text::uuid
  AND j.current AND j.role IN ('owner','admin')
FOR SHARE OF j,t,a
ON CONFLICT (tenant_id) DO UPDATE SET
    engine=excluded.engine, updated_by=excluded.updated_by, updated_at=clock_timestamp();

-- name: PendingWorkflowApprovals :one
-- Parallel branches can have more than one form for the same paused run.
SELECT count(DISTINCT r.id) FROM workflow_runs r
JOIN workflow_pauses p ON p.workflow_run_id=r.id AND p.workflow_id=r.workflow_id AND p.resumed_at IS NULL
JOIN workflow_pause_reasons reason ON reason.pause_id=p.id AND reason.type_ IN ('hitl_required','human_input_required')
JOIN human_input_forms f ON f.id::text=reason.form_id AND f.workflow_run_id=r.id
  AND f.tenant_id=r.tenant_id AND f.app_id=r.app_id AND f.node_id=reason.node_id
  AND f.form_kind='runtime' AND f.status='waiting'
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.status='paused';
