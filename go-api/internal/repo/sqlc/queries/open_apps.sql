-- The cross-workspace feed is ordered by membership workspace, then the
-- workspace's last-modified order. Apply every visibility gate before the
-- window count, so neither a page nor its total reveals a denied app.
-- name: OpenApps :many
SELECT count(*) OVER()::bigint AS total, a.id::text AS id, a.name, a.description, a.mode, a.updated_at,
       t.id::text AS tenant, t.name AS workspace_name
FROM jsonb_to_recordset(sqlc.arg(workspaces)::jsonb) AS w(tenant uuid, unrestricted boolean, allowed text[])
JOIN tenants t ON t.id=w.tenant AND t.status<>'archive'
JOIN apps a ON a.tenant_id=t.id
WHERE a.status='normal' AND a.enable_api AND a.mode IN ('chat','agent-chat','advanced-chat','workflow')
 AND (sqlc.arg(account)::text='' OR EXISTS (
    SELECT 1 FROM tenant_account_joins j JOIN accounts u ON u.id=j.account_id
    WHERE j.tenant_id=t.id AND j.account_id=nullif(sqlc.arg(account)::text,'')::uuid AND u.status='active'))
 AND (w.unrestricted OR a.id::text=ANY(w.allowed) OR a.maintainer=nullif(sqlc.arg(account)::text,'')::uuid)
 AND (sqlc.arg(all_apps)::boolean OR a.id::text=ANY(sqlc.arg(bound)::text[]))
 AND ((sqlc.arg(exact_id)::text<>'' AND a.id=nullif(sqlc.arg(exact_id)::text,'')::uuid)
   OR (sqlc.arg(exact_id)::text='' AND NOT a.is_universal
    AND (sqlc.arg(mode)::text='' OR a.mode=sqlc.arg(mode)::text)
    AND (sqlc.arg(search)::text='' OR strpos(lower(a.name),lower(left(sqlc.arg(search)::text,30)))>0)))
ORDER BY t.created_at,t.id,a.updated_at DESC,a.id
LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint;

-- The Enterprise page establishes both IDs and their order. A stale or
-- inconsistent pair must not supply fields from a different workspace.
-- name: ExternalApps :many
SELECT a.id::text AS id,a.name,a.description,a.mode,a.updated_at,
 t.id::text AS tenant,t.name AS workspace_name
FROM jsonb_array_elements(sqlc.arg(page)::jsonb) WITH ORDINALITY AS ref(item,position)
JOIN tenants t ON t.id=(ref.item->>'tenantId')::uuid AND t.status<>'archive'
JOIN apps a ON a.id=(ref.item->>'appId')::uuid AND a.tenant_id=t.id
WHERE a.status='normal' AND a.enable_api AND a.mode IN ('chat','agent-chat','advanced-chat','workflow','agent')
ORDER BY ref.position;

-- name: PublicAppInfo :one
SELECT a.name,a.description,a.mode,u.name AS author_name,
 ARRAY(SELECT t.name::text FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id
        WHERE b.target_id=a.id AND b.tenant_id=a.tenant_id AND t.type='app'
        ORDER BY b.created_at,b.id)::text[] AS tags
FROM apps a LEFT JOIN accounts u ON u.id=a.created_by
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND a.enable_api AND a.status='normal';
