-- name: WorkspaceSkills :one
WITH filtered AS MATERIALIZED (
 SELECT s.* FROM skills s WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid
 AND (sqlc.arg(skill)::text='' OR s.id::text=sqlc.arg(skill)::text)
 AND (sqlc.arg(keyword)::text='' OR strpos(lower(s.name),lower(sqlc.arg(keyword)::text))>0
    OR strpos(lower(s.display_name),lower(sqlc.arg(keyword)::text))>0
    OR strpos(lower(s.description),lower(sqlc.arg(keyword)::text))>0)
 AND NOT EXISTS (
  SELECT FROM unnest(sqlc.arg(tags)::text[]) AS search(term) WHERE NOT EXISTS (
   SELECT FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id
   WHERE b.tenant_id=s.tenant_id AND b.target_id=s.id AND t.type='skill' AND lower(t.name)=lower(search.term)))
), page AS (
 SELECT * FROM filtered ORDER BY updated_at DESC,id DESC LIMIT sqlc.arg(page_limit)::int OFFSET sqlc.arg(page_offset)::bigint
)
SELECT json_build_object('total',(SELECT count(*) FROM filtered),
 'data',coalesce(json_agg(json_build_object(
 'id',p.id,'name',p.name,'display_name',p.display_name,'icon',p.icon,'description',p.description,
 'name_manually_edited',p.name_manually_edited,'visibility',p.visibility,
 'tags',coalesce((SELECT json_agg(t.name ORDER BY b.created_at,b.id)
      FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id
      WHERE b.tenant_id=p.tenant_id AND b.target_id=p.id AND t.type='skill'),'[]'::json),
 'reference_count',(SELECT count(*) FROM agent_skill_bindings b WHERE b.tenant_id=p.tenant_id AND b.skill_id=p.id),
 'latest_published_version_id',p.latest_published_version_id,'latest_published_version_number',v.version_number,
 'latest_published_at',floor(extract(epoch FROM v.created_at))::bigint,
 'created_by',p.created_by,'updated_by',p.updated_by,'created_by_name',a.name,'updated_by_name',u.name,
 'created_at',floor(extract(epoch FROM p.created_at))::bigint,'updated_at',floor(extract(epoch FROM p.updated_at))::bigint
 ) ORDER BY p.updated_at DESC,p.id DESC),'[]'::json))::jsonb AS payload
FROM page p
LEFT JOIN accounts a ON a.id=p.created_by LEFT JOIN accounts u ON u.id=p.updated_by
LEFT JOIN skill_versions v ON v.skill_id=p.id AND v.id=p.latest_published_version_id;

-- name: SkillFiles :one
SELECT coalesce(json_agg(json_build_object(
 'id',f.id,'path',f.path,'kind',f.kind,'storage',f.storage,'mime_type',f.mime_type,
 'content',CASE WHEN f.storage='text' THEN f.content_text END,'tool_file_id',f.tool_file_id,'size',f.size,'hash',f.hash
 ) ORDER BY f.path),'[]'::json)::jsonb AS payload
FROM skill_draft_files f JOIN skills s ON s.id=f.skill_id
WHERE s.id=sqlc.arg(skill)::text::uuid AND s.tenant_id=sqlc.arg(tenant)::text::uuid
 AND (sqlc.arg(filter_path)::text='' OR f.path=sqlc.arg(filter_path)::text);

-- name: LockSkill :one
SELECT id::text FROM skills WHERE id=sqlc.arg(skill)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid FOR UPDATE;

-- name: SkillNames :many
SELECT name FROM skills WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id::text<>sqlc.arg(exclude_id)::text;

-- name: InsertSkill :exec
INSERT INTO skills(id,tenant_id,name,display_name,icon,description,name_manually_edited,visibility,created_by,updated_by)
VALUES(sqlc.arg(skill)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(name),sqlc.arg(display_name),sqlc.arg(icon),
 sqlc.arg(description),sqlc.arg(manual)::boolean,'workspace',sqlc.arg(account)::text::uuid,sqlc.arg(account)::text::uuid);

-- name: UpdateSkill :execrows
UPDATE skills SET name=sqlc.arg(name),display_name=sqlc.arg(display_name),icon=sqlc.arg(icon),description=sqlc.arg(description),
 name_manually_edited=sqlc.arg(manual)::boolean,latest_published_version_id=sqlc.narg(published)::text::uuid,
 updated_by=sqlc.arg(account)::text::uuid,updated_at=clock_timestamp() AT TIME ZONE 'UTC'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(skill)::text::uuid;

-- name: InsertSkillFiles :exec
INSERT INTO skill_draft_files(id,skill_id,path,kind,storage,mime_type,content_text,tool_file_id,size,hash)
SELECT f.id,sqlc.arg(skill)::text::uuid,f.path,f.kind,f.storage,f.mime_type,f.content,f.tool_file_id,f.size,f.hash
FROM jsonb_to_recordset(sqlc.arg(files)::jsonb)
 AS f(id uuid,path text,kind text,storage text,mime_type text,content text,tool_file_id uuid,size bigint,hash text)
ON CONFLICT (skill_id,path) DO UPDATE SET kind=EXCLUDED.kind,storage=EXCLUDED.storage,
 mime_type=EXCLUDED.mime_type,content_text=EXCLUDED.content_text,tool_file_id=EXCLUDED.tool_file_id,
 size=EXCLUDED.size,hash=EXCLUDED.hash,updated_at=clock_timestamp() AT TIME ZONE 'UTC'
WHERE (skill_draft_files.kind,skill_draft_files.storage,skill_draft_files.mime_type,skill_draft_files.content_text,
       skill_draft_files.tool_file_id,skill_draft_files.size,skill_draft_files.hash)
 IS DISTINCT FROM (EXCLUDED.kind,EXCLUDED.storage,EXCLUDED.mime_type,EXCLUDED.content_text,
                   EXCLUDED.tool_file_id,EXCLUDED.size,EXCLUDED.hash);

-- name: UpdateSkillMarkdown :exec
UPDATE skill_draft_files SET content_text=sqlc.arg(content)::text,hash=sqlc.arg(digest)::text,
 size=sqlc.arg(bytes)::bigint,updated_at=clock_timestamp() AT TIME ZONE 'UTC'
WHERE skill_id=sqlc.arg(skill)::text::uuid AND path='SKILL.md' AND storage='text';

-- name: ClearSkillFiles :exec
DELETE FROM skill_draft_files WHERE skill_id=sqlc.arg(skill)::text::uuid;

-- name: SkillTagCounts :many
SELECT t.name AS tag,count(b.id)::int AS usage_count
FROM tags t LEFT JOIN tag_bindings b ON b.tag_id=t.id AND b.tenant_id=t.tenant_id
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.type='skill'
GROUP BY t.id,t.name ORDER BY usage_count DESC,lower(t.name),t.id;

-- name: ClearSkillTags :exec
DELETE FROM tag_bindings b USING tags t WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid
AND b.target_id=sqlc.arg(skill)::text::uuid AND b.tag_id=t.id AND b.tenant_id=t.tenant_id AND t.type='skill';

-- name: PruneSkillFiles :exec
DELETE FROM skill_draft_files WHERE skill_id=sqlc.arg(skill)::text::uuid AND path<>ALL(sqlc.arg(remaining)::text[]);

-- name: SkillBlob :one
SELECT file_key, size, mimetype, name FROM tool_files
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(file_id)::text::uuid;

-- name: SkillToolSizes :many
SELECT id::text AS id,size FROM tool_files
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY id FOR SHARE;

-- name: StoreSkillBlob :exec
INSERT INTO tool_files(id,tenant_id,user_id,file_key,name,mimetype,size)
VALUES(sqlc.arg(file_id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(account)::text::uuid,
 sqlc.arg(storage_key),sqlc.arg(name),sqlc.arg(mimetype),sqlc.arg(size));

-- name: DeleteSkill :execrows
WITH owned AS (
 SELECT id,tenant_id FROM skills WHERE id=sqlc.arg(skill)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
), unbind AS (
 DELETE FROM agent_skill_bindings b USING owned o WHERE b.tenant_id=o.tenant_id AND b.skill_id=o.id
), releases AS (
 DELETE FROM skill_versions v USING owned o WHERE v.skill_id=o.id
)
DELETE FROM skills s USING owned o WHERE s.id=o.id;
