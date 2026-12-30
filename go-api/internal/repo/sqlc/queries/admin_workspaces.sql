-- name: CountAllWorkspaces :one
SELECT count(*) FROM tenants;

-- name: AllWorkspaces :many
SELECT id::text AS id,name,status,created_at
FROM tenants ORDER BY created_at DESC,id
LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(page_offset)::int;
