-- name: AgentImportReferences :many
WITH local_files AS (
 SELECT id FROM tool_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=ANY(sqlc.arg(tools)::text[]::uuid[]) ORDER BY id FOR SHARE
), local_uploads AS (
 UPDATE upload_files SET used=true,used_by=sqlc.arg(actor)::text::uuid,used_at=CURRENT_TIMESTAMP
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(uploads)::text[]::uuid[]) RETURNING id
), local_datasets AS (
 SELECT id FROM datasets WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=ANY(sqlc.arg(datasets)::text[]::uuid[]) ORDER BY id FOR SHARE
)
SELECT 'tool_file'::text AS kind,id::text AS id FROM local_files
UNION ALL SELECT 'upload_file'::text,id::text FROM local_uploads
UNION ALL SELECT 'dataset'::text,id::text FROM local_datasets;

-- YAML references workspace skills by name. Snapshot and draft bindings are
-- created from the same tenant lookup, retaining their original priorities.
-- name: RestoreAgentImportSkills :many
WITH selected AS (
 SELECT s.id,s.name,s.tenant_id,(b.value->>'priority')::integer AS priority FROM jsonb_array_elements(sqlc.arg(bindings)::jsonb) AS b
 JOIN skills s ON s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.name=b.value->>'name'
), bound AS (
 INSERT INTO agent_skill_bindings(id,tenant_id,agent_id,skill_id,priority,created_by)
 SELECT gen_random_uuid(),s.tenant_id,g.id,s.id,s.priority,sqlc.arg(actor)::text::uuid
 FROM selected s JOIN agents g ON g.tenant_id=s.tenant_id AND g.id=sqlc.arg(agent)::text::uuid
 WHERE g.status='active' AND g.scope='roster' AND g.source='imported'
 RETURNING tenant_id,agent_id,skill_id,priority,created_by
), published AS (
 INSERT INTO agent_skill_binding_snapshots(id,tenant_id,agent_id,config_snapshot_id,skill_id,priority,created_by)
 SELECT gen_random_uuid(),b.tenant_id,b.agent_id,v.id,b.skill_id,b.priority,b.created_by
 FROM bound b JOIN agent_config_snapshots v ON v.agent_id=b.agent_id AND v.tenant_id=b.tenant_id
 AND v.id=sqlc.arg(snapshot)::text::uuid
 RETURNING skill_id
)
SELECT s.name FROM selected s JOIN published p ON p.skill_id=s.id;

-- name: LockPackageImport :exec
-- Wait for a possibly disconnected COMMIT before deciding which files to remove.
SELECT pg_advisory_xact_lock(hashtextextended('app-package:' || sqlc.arg(file_id)::text, 0));

-- name: RegisteredPackageFiles :many
SELECT key::text AS object_key FROM upload_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=ANY(sqlc.arg(ids)::text[]::uuid[])
UNION ALL
SELECT file_key::text AS object_key FROM tool_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=ANY(sqlc.arg(ids)::text[]::uuid[]);
