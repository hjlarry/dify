-- name: RetiredCallFiles :many
-- Terminal children cannot publish new artifacts. Exclude every delivered
-- file, even if the delivery was consumed or the parent is already closed.
SELECT f.id::text AS file_id, f.tenant_id::text AS tenant, f.file_key, f.agent_run_id::text AS native
FROM tool_files f WHERE f.agent_run_id IS NOT NULL AND EXISTS (
 SELECT 1 FROM agent_calls c WHERE c.tenant_id=f.tenant_id
 AND c.target_kind IN ('dify','temporary') AND c.terminal_at IS NOT NULL
 AND replace(c.execution_ref,'-','')=replace(f.agent_run_id::text,'-',''))
 AND NOT EXISTS (SELECT 1 FROM agent_call_files d WHERE d.tenant_id=f.tenant_id AND d.file_id=f.id)
 AND NOT EXISTS (SELECT 1 FROM agent_call_parent_runs p WHERE p.tenant_id=f.tenant_id AND p.native_run_id=f.agent_run_id AND p.parent_call_id IS NULL)
 AND NOT EXISTS (SELECT 1 FROM tool_files other WHERE other.id<>f.id AND other.file_key=f.file_key)
 AND NOT EXISTS (SELECT 1 FROM upload_files u WHERE u.key=f.file_key)
 AND f.id>sqlc.arg(after_id)::text::uuid
ORDER BY f.id LIMIT 64;

-- name: ForgetRetiredCallFile :execrows
DELETE FROM tool_files f WHERE f.id=sqlc.arg(file_id)::text::uuid AND f.tenant_id=sqlc.arg(tenant)::text::uuid
 AND f.file_key=sqlc.arg(object_key)::text AND f.agent_run_id=sqlc.arg(native)::text::uuid
 AND NOT EXISTS (SELECT 1 FROM agent_call_files d WHERE d.tenant_id=f.tenant_id AND d.file_id=f.id);
