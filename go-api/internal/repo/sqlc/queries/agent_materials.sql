-- name: AgentCallMaterials :many
-- A transfer cannot select a blob key. A ToolFile requires the producer's
-- native run or an accepted delivery in this exact parent, even within a tenant.
SELECT u.id::text AS id,u.name::text AS name,u.size::bigint AS size,u.extension::text AS extension,
    coalesce(u.mime_type,'')::text AS media,'local_file'::text AS method
FROM upload_files u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid
 AND u.id=ANY(sqlc.arg(uploads)::text[]::uuid[])
UNION ALL
SELECT t.id::text,t.name::text,t.size::bigint,''::text,t.mimetype::text,'tool_file'::text
FROM tool_files t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid
 AND t.id=ANY(sqlc.arg(tools)::text[]::uuid[])
 AND (t.agent_run_id=nullif(sqlc.arg(native)::text,'')::uuid OR EXISTS(
   SELECT 1 FROM agent_call_files f JOIN agent_calls c ON c.id=f.call_id AND c.tenant_id=f.tenant_id
    WHERE f.tenant_id=t.tenant_id AND f.file_id=t.id
    AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid));
