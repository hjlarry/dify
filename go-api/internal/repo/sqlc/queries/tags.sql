-- name: ListTags :many
SELECT t.id::text AS id,t.name,t.type,
   ((SELECT count(*) FROM tag_bindings b WHERE b.tenant_id=t.tenant_id AND b.tag_id=t.id)
    + CASE WHEN t.type='knowledge' THEN (SELECT count(*) FROM knowledge_fs_space_tag_bindings b
       WHERE b.tenant_id=t.tenant_id AND b.tag_id=t.id) ELSE 0 END)::text AS binding_count
FROM tags t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.type=sqlc.arg(kind)::text
AND strpos(lower(t.name),lower(sqlc.arg(keyword)::text))>0
AND (sqlc.arg(tag)::text='' OR t.id::text=sqlc.arg(tag)::text)
ORDER BY t.created_at DESC,t.id DESC;

-- name: GetTagPool :one
SELECT type FROM tags WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(tag)::text::uuid;

-- name: LockTagPool :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(scope)::text,0));

-- name: DuplicateTag :one
SELECT EXISTS(SELECT 1 FROM tags t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid
AND t.type=sqlc.arg(kind)::text AND t.id::text<>sqlc.arg(exclude_id)::text AND
CASE WHEN t.type='skill' THEN lower(t.name)=lower(sqlc.arg(name)::text) ELSE t.name=sqlc.arg(name)::text END) AS conflict;

-- name: InsertTag :one
INSERT INTO tags(tenant_id,name,type,created_by)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(name),sqlc.arg(kind),sqlc.arg(account)::text::uuid)
RETURNING id::text;

-- name: UpdateTag :execrows
UPDATE tags SET name=sqlc.arg(name) WHERE id=sqlc.arg(tag)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND type=sqlc.arg(kind);

-- name: DeleteTag :execrows
WITH cleanup AS (
    DELETE FROM tag_bindings b USING tags t WHERE t.id=b.tag_id AND t.tenant_id=b.tenant_id AND t.id=sqlc.arg(tag)::text::uuid
        AND t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.type=sqlc.arg(kind)::text
)
DELETE FROM tags WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(tag)::text::uuid AND type=sqlc.arg(kind)::text;

-- name: LockTagTarget :one
SELECT CASE sqlc.arg(kind)::text
    WHEN 'app' THEN EXISTS(SELECT 1 FROM apps a WHERE a.id=sqlc.arg(target)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid FOR SHARE)
    WHEN 'knowledge' THEN EXISTS(SELECT 1 FROM datasets d WHERE d.id=sqlc.arg(target)::text::uuid AND d.tenant_id=sqlc.arg(tenant)::text::uuid FOR SHARE)
    WHEN 'agent' THEN EXISTS(SELECT 1 FROM agents g WHERE g.id=sqlc.arg(target)::text::uuid AND g.tenant_id=sqlc.arg(tenant)::text::uuid
        AND g.status='active' AND g.scope='roster' AND g.agent_kind='dify_agent' FOR UPDATE)
    WHEN 'skill' THEN EXISTS(SELECT 1 FROM skills k WHERE k.id=sqlc.arg(target)::text::uuid AND k.tenant_id=sqlc.arg(tenant)::text::uuid FOR SHARE)
    ELSE false END::boolean AS present;

-- name: BindTags :exec
INSERT INTO tag_bindings(tenant_id,tag_id,target_id,created_by)
SELECT t.tenant_id,t.id,sqlc.arg(target)::text::uuid,sqlc.arg(account)::text::uuid FROM tags t
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.type=sqlc.arg(kind)::text AND t.id::text=ANY(sqlc.arg(tags)::text[])
AND NOT EXISTS(SELECT 1 FROM tag_bindings b WHERE b.tenant_id=t.tenant_id AND b.tag_id=t.id AND b.target_id=sqlc.arg(target)::text::uuid);

-- name: UnbindTags :exec
DELETE FROM tag_bindings b USING tags t
WHERE b.tenant_id=t.tenant_id AND t.id=b.tag_id AND t.tenant_id=sqlc.arg(tenant)::text::uuid
AND t.type=sqlc.arg(kind)::text AND b.target_id=sqlc.arg(target)::text::uuid AND t.id::text=ANY(sqlc.arg(tags)::text[]);
