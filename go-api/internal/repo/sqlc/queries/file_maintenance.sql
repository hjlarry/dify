-- name: UnregisteredObjects :many
SELECT k.item::text AS object_key
FROM unnest(sqlc.arg(keys)::text[]) AS k(item)
WHERE NOT EXISTS (SELECT 1 FROM upload_files f WHERE f.key=k.item)
AND NOT EXISTS (SELECT 1 FROM tool_files f WHERE f.file_key=k.item)
AND NOT EXISTS (SELECT 1 FROM workflow_pauses p WHERE p.state_object_key=k.item)
ORDER BY k.item;
