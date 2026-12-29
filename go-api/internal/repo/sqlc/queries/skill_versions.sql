-- name: SkillVersions :many
SELECT v.id::text AS id,v.skill_id::text AS skill_id,v.version_number,v.version_name,v.publish_note,
       v.hash_code,v.archive_size,v.archive_tool_file_id::text AS archive_id,
       coalesce(v.published_by::text,'')::text AS publisher, a.name AS publisher_name,
       coalesce(s.latest_published_version_id=v.id,false)::boolean AS latest,
       floor(extract(epoch FROM v.created_at))::bigint AS created
FROM skill_versions v
JOIN skills s ON s.id=v.skill_id
LEFT JOIN accounts a ON a.id=v.published_by
WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.id=sqlc.arg(skill)::text::uuid
 AND (sqlc.arg(version)::text='' OR v.id::text=sqlc.arg(version)::text)
ORDER BY v.version_number DESC;

-- name: NextSkillVersion :one
SELECT (coalesce(max(version_number),0)+1)::integer AS next_number FROM skill_versions
WHERE skill_id=sqlc.arg(skill)::text::uuid;

-- name: AddSkillVersion :exec
INSERT INTO skill_versions(id,skill_id,version_number,version_name,publish_note,manifest,
 archive_tool_file_id,hash_code,archive_size,published_by)
VALUES(sqlc.arg(version)::text::uuid,sqlc.arg(skill)::text::uuid,sqlc.arg(number)::integer,
 sqlc.arg(version_name)::text,sqlc.arg(note)::text,sqlc.arg(manifest)::text,
 sqlc.arg(archive_id)::text::uuid,sqlc.arg(hash_code)::text,sqlc.arg(size)::bigint,sqlc.arg(account)::text::uuid);

-- name: EditSkillVersion :execrows
UPDATE skill_versions SET version_name=sqlc.arg(version_name)::text,publish_note=sqlc.arg(note)::text,
 updated_at=clock_timestamp() AT TIME ZONE 'UTC'
WHERE skill_id=sqlc.arg(skill)::text::uuid AND id::text=sqlc.arg(version)::text;

-- name: RemoveSkillVersion :execrows
DELETE FROM skill_versions WHERE skill_id=sqlc.arg(skill)::text::uuid AND id::text=sqlc.arg(version)::text;

-- name: LastSkillVersion :one
SELECT id::text FROM skill_versions
WHERE skill_id=sqlc.arg(skill)::text::uuid ORDER BY version_number DESC LIMIT 1;
