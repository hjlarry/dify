-- name: OrphanDraftCounts :many
SELECT v.app_id::text AS app,count(*)::bigint AS variables,count(v.file_id)::bigint AS files
FROM workflow_draft_variables v
WHERE NOT EXISTS(SELECT FROM apps a WHERE a.id=v.app_id)
 AND NOT EXISTS(SELECT FROM go_app_deletions d WHERE d.app_id=v.app_id)
GROUP BY v.app_id ORDER BY variables DESC,v.app_id;

-- Each variable file may have more than one old reference. The last
-- batch referencing it owns cleanup. Never follow a cross-app link.
-- name: OrphanDraftBatch :many
WITH batch AS MATERIALIZED (
 SELECT v.id,v.app_id,v.file_id FROM workflow_draft_variables v
 WHERE v.app_id=sqlc.arg(app)::text::uuid
 AND (sqlc.arg(after_id)::text='' OR v.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
 AND NOT EXISTS(SELECT FROM apps a WHERE a.id=v.app_id)
 AND NOT EXISTS(SELECT FROM go_app_deletions d WHERE d.app_id=v.app_id)
 ORDER BY v.id LIMIT sqlc.arg(batch_size)::int
)
SELECT b.id::text AS id,coalesce(b.file_id::text,'')::text AS linked,
 coalesce(f.id::text,'')::text AS draft,coalesce(f.tenant_id::text,'')::text AS tenant,
 coalesce(u.id::text,'')::text AS upload,coalesce(u.key,'')::text AS object_key,coalesce(u.storage_type,'')::text AS storage
FROM batch b LEFT JOIN workflow_draft_variable_files f ON f.id=b.file_id AND f.app_id=b.app_id
 AND NOT EXISTS(SELECT FROM workflow_draft_variables v WHERE v.file_id=f.id AND v.id NOT IN (SELECT id FROM batch))
LEFT JOIN upload_files u ON u.id=f.upload_file_id AND u.tenant_id=f.tenant_id
 AND NOT EXISTS(SELECT FROM workflow_draft_variable_files other WHERE other.upload_file_id=u.id AND other.id<>f.id)
 AND NOT EXISTS(SELECT FROM workflow_node_execution_offload o WHERE o.file_id=u.id)
 AND NOT EXISTS(SELECT FROM message_files m WHERE m.upload_file_id=u.id)
 AND NOT EXISTS(SELECT FROM human_input_form_upload_files h WHERE h.upload_file_id=u.id)
 AND NOT EXISTS(SELECT FROM segment_attachment_bindings s WHERE s.attachment_id=u.id)
 AND NOT EXISTS(SELECT FROM knowledge_fs_staged_uploads k WHERE k.upload_file_id=u.id)
 AND NOT EXISTS(SELECT FROM knowledge_fs_upgrade_file_leases l WHERE l.old_upload_file_id=u.id AND l.status='active' AND l.expires_at>now())
 AND NOT EXISTS(SELECT FROM accounts a WHERE a.avatar=u.id::text OR a.avatar=u.key)
 AND NOT EXISTS(SELECT FROM upload_files other WHERE other.key=u.key AND other.id<>u.id)
 AND NOT EXISTS(SELECT FROM tool_files t WHERE t.file_key=u.key)
ORDER BY b.id;

-- name: FinishOrphanDraftBatch :one
WITH done AS MATERIALIZED (
 SELECT (value->>'id')::uuid AS id,nullif(value->>'linked','')::uuid AS linked,
 nullif(value->>'draft','')::uuid AS draft,nullif(value->>'tenant','')::uuid AS tenant,
 nullif(value->>'upload','')::uuid AS upload,value->>'object_key' AS object_key
 FROM jsonb_array_elements(sqlc.arg(done)::jsonb)
), removed AS (
 DELETE FROM workflow_draft_variables v USING done x
 WHERE v.id=x.id AND v.app_id=sqlc.arg(app)::text::uuid AND v.file_id IS NOT DISTINCT FROM x.linked
 AND NOT EXISTS(SELECT FROM apps a WHERE a.id=v.app_id)
 AND NOT EXISTS(SELECT FROM go_app_deletions d WHERE d.app_id=v.app_id)
 RETURNING v.id,v.file_id
), drafts AS (
 DELETE FROM workflow_draft_variable_files f USING done x
 WHERE f.id=x.draft AND f.tenant_id=x.tenant AND f.app_id=sqlc.arg(app)::text::uuid AND f.id=x.linked
 AND NOT EXISTS(SELECT FROM workflow_draft_variables v WHERE v.file_id=f.id AND v.id NOT IN (SELECT id FROM removed))
 RETURNING f.id,f.tenant_id,f.upload_file_id
), uploads AS (
 DELETE FROM upload_files u USING drafts f,done x
 WHERE f.id=x.draft AND u.id=f.upload_file_id AND u.id=x.upload AND u.tenant_id=f.tenant_id AND u.key=x.object_key
 RETURNING u.id
)
SELECT (SELECT count(*) FROM removed)::bigint AS variables,
 (SELECT count(*) FROM drafts)::bigint AS files,(SELECT count(*) FROM uploads)::bigint AS objects;
