-- List and detail share the same ordering. Each binding is scoped to the
-- workspace on both sides of the join.
-- name: ProductSpaceTags :many
SELECT b.control_space_id::text AS control,t.id::text AS id,t.name
FROM knowledge_fs_space_tag_bindings b
JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id AND t.type='knowledge'
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.control_space_id=ANY(sqlc.arg(controls)::text[]::uuid[])
ORDER BY b.control_space_id,t.created_at DESC,t.id;

-- name: SelectedSpaceTags :many
SELECT t.id::text AS id,t.name FROM tags t
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.type='knowledge' AND t.id=ANY(sqlc.arg(tags)::text[]::uuid[])
ORDER BY array_position(sqlc.arg(tags)::text[],t.id::text)
FOR SHARE;

-- name: RemoveSpaceTags :exec
DELETE FROM knowledge_fs_space_tag_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND control_space_id=sqlc.arg(control)::text::uuid AND NOT (tag_id=ANY(sqlc.arg(tags)::text[]::uuid[]));

-- name: AssignSpaceTags :exec
INSERT INTO knowledge_fs_space_tag_bindings(id,tenant_id,control_space_id,tag_id,created_by)
SELECT gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,t.id,sqlc.arg(actor)::text::uuid
FROM tags t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.type='knowledge'
 AND t.id=ANY(sqlc.arg(tags)::text[]::uuid[])
ON CONFLICT(tenant_id,control_space_id,tag_id) DO NOTHING;
