-- name: ResourceTokenPage :one
WITH matched AS (
    SELECT DISTINCT k.id,k.created_at FROM resource_access_tokens k
    LEFT JOIN resource_access_tokens_relation r ON r.token_id=k.id
    LEFT JOIN apps a ON a.id=r.app_id AND a.tenant_id=k.tenant_id
    LEFT JOIN datasets d ON d.id=r.dataset_id AND d.tenant_id=k.tenant_id
    WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND (
        sqlc.arg(keyword)::text='' OR
        strpos(lower(k.name),lower(sqlc.arg(keyword)::text))>0 OR
        strpos(lower(k.track_id),lower(sqlc.arg(keyword)::text))>0 OR
        strpos(lower(k.token),lower(sqlc.arg(keyword)::text))>0 OR
        strpos(lower(a.name),lower(sqlc.arg(keyword)::text))>0 OR
        strpos(lower(d.name),lower(sqlc.arg(keyword)::text))>0)
)
SELECT (SELECT count(*) FROM matched)::bigint AS total,
    ARRAY(SELECT id::text FROM matched ORDER BY created_at DESC,id
        LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint)::text[] AS ids;

-- name: ResourceTokenRows :many
SELECT k.id::text AS token_id,r.id::text AS relation_id,k.name,k.track_id,k.token,
    r.resource_type, coalesce(r.app_id,r.dataset_id)::text AS resource_id,
    coalesce(a.name,d.name,'')::text AS resource_name,k.created_at,k.last_used_at
FROM resource_access_tokens k JOIN resource_access_tokens_relation r ON r.token_id=k.id
LEFT JOIN apps a ON a.id=r.app_id AND a.tenant_id=k.tenant_id
LEFT JOIN datasets d ON d.id=r.dataset_id AND d.tenant_id=k.tenant_id
WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.id::text=ANY(sqlc.arg(ids)::text[])
ORDER BY k.created_at DESC,k.id,r.created_at DESC,r.id;

-- name: LockResourceApp :one
SELECT (status='normal' AND enable_api)::boolean AS enabled FROM apps
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(resource)::text::uuid FOR UPDATE;

-- name: LockResourceDataset :one
SELECT enable_api FROM datasets
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(resource)::text::uuid FOR UPDATE;

-- name: LockResourceToken :one
SELECT id::text FROM resource_access_tokens
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(credential)::text::uuid FOR UPDATE;

-- name: InsertResourceToken :exec
INSERT INTO resource_access_tokens(id,tenant_id,name,track_id,token,created_by)
VALUES(sqlc.arg(credential)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(name),
    sqlc.arg(track_id),sqlc.arg(token),sqlc.arg(account)::text::uuid);

-- name: RenameResourceToken :exec
UPDATE resource_access_tokens SET name=sqlc.arg(name)
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(credential)::text::uuid;

-- name: BindResource :exec
INSERT INTO resource_access_tokens_relation(id,token_id,resource_type,app_id,dataset_id)
SELECT sqlc.arg(relation)::text::uuid,k.id,sqlc.arg(kind)::varchar,
    CASE WHEN sqlc.arg(kind)::varchar='app' THEN sqlc.arg(resource)::text::uuid END,
    CASE WHEN sqlc.arg(kind)::varchar='knowledge' THEN sqlc.arg(resource)::text::uuid END
FROM resource_access_tokens k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.id=sqlc.arg(credential)::text::uuid
ON CONFLICT DO NOTHING;

-- name: PruneResourceBindings :exec
DELETE FROM resource_access_tokens_relation r USING resource_access_tokens k
WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.id=sqlc.arg(credential)::text::uuid AND r.token_id=k.id
AND NOT ((r.resource_type || ':' || coalesce(r.app_id,r.dataset_id)::text)=ANY(sqlc.arg(retained)::text[]));

-- name: DeleteTokenRelations :execrows
DELETE FROM resource_access_tokens_relation rel USING resource_access_tokens k
WHERE rel.token_id=k.id AND k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.id=sqlc.arg(credential)::text::uuid
AND EXISTS (SELECT 1 FROM resource_access_tokens_relation r WHERE r.token_id=k.id AND r.id=sqlc.arg(relation)::text::uuid);

-- name: RevokeResourceToken :exec
DELETE FROM resource_access_tokens WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(credential)::text::uuid;

-- name: CheckTokenOwner :one
SELECT j.id::text FROM tenant_account_joins j JOIN tenants t ON t.id=j.tenant_id
WHERE j.account_id=sqlc.arg(account)::text::uuid AND j.tenant_id=sqlc.arg(tenant)::text::uuid
AND j.current AND j.role='owner' AND t.status='normal' FOR SHARE;
