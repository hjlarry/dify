-- name: AccessSyncMemberIDs :many
WITH resources AS (
 SELECT id FROM apps WHERE sqlc.arg(kind)::text='app' AND tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL
 SELECT id FROM datasets WHERE sqlc.arg(kind)::text='dataset' AND tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL
 SELECT id FROM agents WHERE sqlc.arg(kind)::text='agent' AND tenant_id=sqlc.arg(tenant)::text::uuid
)
SELECT j.account_id::text AS id FROM tenant_account_joins j
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid
 AND (sqlc.arg(cursor_id)::text='' OR j.account_id>nullif(sqlc.arg(cursor_id)::text,'')::uuid)
 AND EXISTS(SELECT FROM resources WHERE id=sqlc.arg(resource)::text::uuid)
ORDER BY j.account_id LIMIT sqlc.arg(page_size)::int;

-- name: AccessSyncResourceIDs :many
WITH resources AS (
 SELECT id FROM apps WHERE sqlc.arg(kind)::text='app' AND tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL
 SELECT id FROM datasets WHERE sqlc.arg(kind)::text='dataset' AND tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL
 SELECT id FROM agents WHERE sqlc.arg(kind)::text='agent' AND tenant_id=sqlc.arg(tenant)::text::uuid
)
SELECT r.id::text AS resource FROM resources r
WHERE (sqlc.arg(cursor_id)::text='' OR r.id>nullif(sqlc.arg(cursor_id)::text,'')::uuid)
 AND EXISTS(SELECT FROM tenant_account_joins WHERE tenant_id=sqlc.arg(tenant)::text::uuid
  AND id=sqlc.arg(membership)::text::uuid AND account_id=sqlc.arg(member)::text::uuid)
ORDER BY r.id LIMIT sqlc.arg(page_size)::int;
