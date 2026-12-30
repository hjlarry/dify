-- name: LockWorkspaceConfig :one
SELECT t.name,t.custom_config,j.role FROM tenants t
JOIN tenant_account_joins j ON j.tenant_id=t.id
WHERE t.id=sqlc.arg(tenant)::text::uuid AND j.account_id=sqlc.arg(account)::text::uuid AND t.status='normal'
FOR UPDATE OF t,j;

-- name: LockWorkspaceLogo :one
SELECT f.id::text AS id FROM upload_files f
WHERE f.id=sqlc.arg(file_id)::text::uuid AND f.tenant_id=sqlc.arg(tenant)::text::uuid FOR SHARE;

-- name: ChangeWorkspaceConfig :exec
UPDATE tenants SET name=sqlc.arg(name)::text,custom_config=sqlc.narg(config)::text,updated_at=now()
WHERE id=sqlc.arg(tenant)::text::uuid;

-- name: HasWorkspaceManager :one
SELECT EXISTS(SELECT 1 FROM tenant_account_joins
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND role IN ('admin','owner'));
