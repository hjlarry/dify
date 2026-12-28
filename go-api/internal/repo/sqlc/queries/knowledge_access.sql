-- name: GetDatasetKey :one
SELECT k.id::text AS credential, k.tenant_id::text AS tenant,
    EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id) AS restricted,
    ARRAY(SELECT b.dataset_id::text FROM dataset_api_token_bindings b
          WHERE b.api_token_id=k.id AND b.resource_type='dataset')::text[] AS grants
FROM api_tokens k WHERE k.token=sqlc.arg(secret) AND k.type='dataset' AND k.tenant_id IS NOT NULL;

-- name: ResourceDatasetGrants :many
SELECT d.id::text FROM resource_access_tokens_relation r
JOIN resource_access_tokens k ON k.id=r.token_id
JOIN datasets d ON d.id=r.dataset_id AND d.tenant_id=k.tenant_id
WHERE k.id=sqlc.arg(credential)::text::uuid AND k.tenant_id=sqlc.arg(tenant)::text::uuid
AND r.resource_type='knowledge';

-- name: TouchDatasetKey :exec
UPDATE api_tokens SET last_used_at=now()
WHERE id=sqlc.arg(credential)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
AND type='dataset' AND (last_used_at IS NULL OR last_used_at<now()-interval '1 minute');

-- name: KnowledgeOwner :one
SELECT a.id::text FROM tenant_account_joins j
JOIN tenants t ON t.id=j.tenant_id AND t.status='normal'
JOIN accounts a ON a.id=j.account_id AND a.status='active'
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.role='owner'
ORDER BY j.created_at LIMIT 1;

-- name: DatasetAccess :one
SELECT d.permission,coalesce(d.maintainer::text,'')::text AS maintainer,d.enable_api,
    EXISTS(SELECT 1 FROM dataset_permissions p WHERE p.tenant_id=d.tenant_id AND p.dataset_id=d.id
        AND p.account_id=sqlc.arg(account)::text::uuid AND p.has_permission) AS granted
FROM datasets d WHERE d.id=sqlc.arg(dataset)::text::uuid AND d.tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: LockKnowledgeWorkspace :one
SELECT id::text FROM tenants WHERE id=sqlc.arg(tenant)::text::uuid AND status='normal' FOR UPDATE;

-- name: LockKnowledgeDataset :one
SELECT id::text FROM datasets WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(dataset)::text::uuid FOR UPDATE;

-- name: LockKnowledgeSpace :one
SELECT id::text FROM knowledge_fs_control_spaces WHERE tenant_id=sqlc.arg(tenant)::text::uuid
AND id=sqlc.arg(space)::text::uuid AND state NOT IN ('deleting','deleted') FOR SHARE;

-- name: CheckDatasetCredential :one
SELECT CASE WHEN sqlc.arg(resource)::boolean THEN EXISTS(
    SELECT 1 FROM resource_access_tokens k JOIN resource_access_tokens_relation r ON r.token_id=k.id
    WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.id=sqlc.arg(credential)::text::uuid
    AND r.resource_type='knowledge' AND r.dataset_id::text=sqlc.arg(dataset)::text)
ELSE EXISTS(
    SELECT 1 FROM api_tokens k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid
    AND k.id=sqlc.arg(credential)::text::uuid AND k.type='dataset'
    AND (NOT EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id)
      OR EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id
          AND b.resource_type='dataset' AND b.dataset_id::text=sqlc.arg(dataset)::text)))
END::boolean AS granted;

-- name: DatasetKeys :many
SELECT k.id::text,k.token,k.created_at,k.last_used_at,
    ARRAY(SELECT b.dataset_id::text FROM dataset_api_token_bindings b
          WHERE b.api_token_id=k.id AND b.resource_type='dataset' ORDER BY b.created_at,b.id)::text[] AS datasets,
    ARRAY(SELECT b.control_space_id::text FROM dataset_api_token_bindings b
          WHERE b.api_token_id=k.id AND b.resource_type='knowledge_fs_space' ORDER BY b.created_at,b.id)::text[] AS spaces
FROM api_tokens k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.type='dataset' ORDER BY k.created_at,k.id;

-- name: AddDatasetKey :one
INSERT INTO api_tokens (tenant_id,type,token)
VALUES(sqlc.arg(tenant)::text::uuid,'dataset',sqlc.arg(secret))
RETURNING id::text,created_at;

-- name: BindDatasetKey :exec
INSERT INTO dataset_api_token_bindings(id,api_token_id,dataset_id,control_space_id,resource_type,created_at)
SELECT sqlc.arg(binding)::text::uuid,k.id,nullif(sqlc.arg(dataset)::text,'')::uuid,
       nullif(sqlc.arg(space)::text,'')::uuid,sqlc.arg(kind),clock_timestamp()
FROM api_tokens k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.type='dataset' AND k.id=sqlc.arg(credential)::text::uuid;

-- name: RevokeDatasetKey :execrows
DELETE FROM api_tokens k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.type='dataset'
AND k.id=sqlc.arg(credential)::text::uuid AND (sqlc.arg(dataset)::text='' OR
    (EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id AND b.dataset_id::text=sqlc.arg(dataset)::text)
    AND NOT EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id AND b.dataset_id::text IS DISTINCT FROM sqlc.arg(dataset)::text)));

-- A key losing its *last* binding would become a tenant-wide credential.
-- Revoke it under the workspace lock before the binding is cascaded away.
-- name: RevokeLastDatasetKeys :exec
DELETE FROM api_tokens k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.type='dataset'
AND EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id AND b.dataset_id=sqlc.arg(dataset)::text::uuid)
AND NOT EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id AND b.dataset_id IS DISTINCT FROM sqlc.arg(dataset)::text::uuid);

-- name: SetDatasetAPI :exec
UPDATE datasets SET enable_api=sqlc.arg(enabled),updated_at=now(),updated_by=sqlc.arg(account)::text::uuid
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(dataset)::text::uuid;
