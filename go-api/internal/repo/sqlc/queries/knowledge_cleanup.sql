-- name: LockCleanupUploads :many
SELECT u.id::text AS id,u.key AS object_key,u.storage_type
FROM upload_files u
WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid AND u.id=ANY(sqlc.arg(files)::text[]::uuid[])
 AND ((sqlc.arg(app)::text='' AND u.created_by_role='account') OR
 (u.created_by_role IN ('end_user','end-user') AND EXISTS(SELECT 1 FROM end_users e
    WHERE e.tenant_id=u.tenant_id AND e.id=u.created_by AND e.app_id=nullif(sqlc.arg(app)::text,'')::uuid)))
ORDER BY u.id FOR UPDATE;

-- name: FileHistoryOverflow :one
SELECT (EXISTS(SELECT 1 FROM messages m JOIN apps a ON m.app_id=a.id
   WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid OFFSET 256)
 OR EXISTS(SELECT 1 FROM conversations c JOIN apps a ON c.app_id=a.id
   WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid OFFSET 256))::boolean AS overflow;

-- name: UnboundUploads :many
WITH candidates AS (
 SELECT u.id,u.tenant_id,u.key AS object_key FROM upload_files u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid
 AND u.id=ANY(sqlc.arg(files)::text[]::uuid[])
)
SELECT c.id::text AS id FROM candidates c WHERE
 NOT EXISTS(SELECT 1 FROM segment_attachment_bindings b WHERE b.tenant_id=c.tenant_id AND b.attachment_id=c.id)
 AND NOT EXISTS(SELECT 1 FROM knowledge_fs_staged_uploads f WHERE f.tenant_id=c.tenant_id AND f.upload_file_id=c.id)
 AND NOT EXISTS(SELECT 1 FROM knowledge_fs_upgrade_file_leases l JOIN knowledge_fs_upgrade_jobs j ON j.id=l.job_id
       WHERE j.tenant_id=c.tenant_id AND l.old_upload_file_id=c.id AND l.status='active' AND l.expires_at>now())
 AND NOT EXISTS(SELECT 1 FROM message_files f WHERE f.upload_file_id=c.id
   AND (NOT sqlc.arg(ignore_dangling_messages)::boolean OR EXISTS (SELECT 1 FROM messages m WHERE m.id=f.message_id)))
 AND NOT EXISTS(SELECT 1 FROM workflow_draft_variable_files f WHERE f.upload_file_id=c.id)
 AND NOT EXISTS(SELECT 1 FROM workflow_node_execution_offload f WHERE f.file_id=c.id)
 AND NOT EXISTS(SELECT 1 FROM human_input_form_upload_files f WHERE f.upload_file_id=c.id)
 AND NOT EXISTS(SELECT 1 FROM accounts a WHERE a.avatar=c.id::text OR a.avatar=c.object_key)
 AND NOT EXISTS(SELECT 1 FROM upload_files u WHERE u.key=c.object_key AND u.id<>c.id)
 AND NOT EXISTS(SELECT 1 FROM tool_files tf WHERE tf.file_key=c.object_key);

-- name: OpaqueFileOwners :many
SELECT u.key AS object_key FROM upload_files u
WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid AND
 (EXISTS(SELECT 1 FROM workflow_draft_variable_files f JOIN workflow_draft_variables v ON v.file_id=f.id
   WHERE f.tenant_id=u.tenant_id AND f.upload_file_id=u.id)
 OR EXISTS(SELECT 1 FROM workflow_node_execution_offload o JOIN workflow_node_executions n ON n.id=o.node_execution_id
   WHERE o.tenant_id=u.tenant_id AND n.tenant_id=u.tenant_id AND o.file_id=u.id))
UNION
SELECT p.state_object_key FROM workflow_pauses p JOIN workflow_runs r ON r.id=p.workflow_run_id
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND p.resumed_at IS NULL;

-- name: RemoveCleanupUploads :execrows
DELETE FROM upload_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(files)::text[]::uuid[]);

-- name: ReadFileCleanup :one
SELECT details FROM go_knowledge_jobs WHERE id=sqlc.arg(job_id)::bigint AND tenant_id=sqlc.arg(tenant)::text::uuid AND kind='files';

-- name: StoreFileCleanup :execrows
UPDATE go_knowledge_jobs SET details=sqlc.arg(details)::jsonb WHERE id=sqlc.arg(job_id)::bigint
 AND tenant_id=sqlc.arg(tenant)::text::uuid AND lease=sqlc.arg(lease)::text::uuid
 AND kind='files' AND completed_at IS NULL AND available_at>clock_timestamp();

-- name: UploadPayloadReferences :many
WITH owner_apps AS (SELECT a.id FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid),
payloads AS NOT MATERIALIZED (
 SELECT concat_ws(' ',d.file_id,d.data_source_info) AS body FROM documents d WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT concat_ws(' ',s.content,s.answer) FROM document_segments s WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT c.content FROM child_chunks c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT k.icon_info::text FROM datasets k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT w.graph FROM workflows w WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT concat_ws(' ',r.graph,r.inputs,r.outputs) FROM workflow_runs r WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT concat_ws(' ',e.inputs,e.outputs,e.process_data,e.execution_metadata)
   FROM workflow_node_executions e WHERE e.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT v.value FROM workflow_draft_variables v JOIN owner_apps a ON v.app_id=a.id
 UNION ALL SELECT v.data::text FROM workflow_conversation_variables v JOIN owner_apps a ON v.app_id=a.id
 UNION ALL SELECT concat_ws(' ',h.form_definition,h.rendered_content,h.submitted_data)
   FROM human_input_forms h WHERE h.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT concat_ws(' ',m.inputs,m.message,m.answer,m.message_metadata) FROM messages m JOIN owner_apps a ON m.app_id=a.id
 UNION ALL SELECT concat_ws(' ',c.inputs,c.introduction,c.system_instruction) FROM conversations c JOIN owner_apps a ON c.app_id=a.id
 UNION ALL SELECT a.icon FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT s.icon FROM sites s JOIN owner_apps a ON s.app_id=a.id
 UNION ALL SELECT p.icon::text FROM tool_mcp_providers p WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT a.icon FROM agents a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT d.config_snapshot::text FROM agent_config_drafts d WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT c.config_snapshot::text FROM agent_config_snapshots c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT b.session_snapshot::text FROM agent_workspace_bindings b WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT b.node_job_config::text FROM workflow_agent_node_bindings b WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT t.custom_config FROM tenants t WHERE t.id=sqlc.arg(tenant)::text::uuid
 UNION ALL SELECT concat_ws(' ',encode(j.payload,'escape'),encode(j.checkpoint,'escape'))
 FROM go_workflow_jobs j WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.state<>'finished'
 UNION ALL SELECT j.details::text FROM go_knowledge_jobs j
 WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.completed_at IS NULL AND j.kind<>'files'
 UNION ALL SELECT i.payload::text FROM go_knowledge_fs_initial_sources i
 WHERE i.tenant_id=sqlc.arg(tenant)::text::uuid AND i.state='queued'
)
SELECT DISTINCT u.id::text AS ref FROM upload_files u
JOIN payloads p ON strpos(lower(p.body),u.id::text)>0 OR strpos(p.body,u.key)>0
WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid AND u.id=ANY(sqlc.arg(files)::text[]::uuid[])
UNION ALL
SELECT (regexp_matches(p.body,'dify-file-ref:[A-Za-z0-9_-]+={0,2}','g'))[1]::text AS ref
FROM payloads p WHERE strpos(p.body,'dify-file-ref:')>0
LIMIT CASE WHEN sqlc.arg(full_history)::boolean THEN NULL ELSE 4097 END;

-- name: DeferUpgradeCleanup :exec
UPDATE knowledge_fs_upgrade_file_leases l
SET cleanup_requested_at=now(),updated_at=now()
FROM knowledge_fs_upgrade_jobs j
WHERE j.id=l.job_id AND j.tenant_id=sqlc.arg(tenant)::text::uuid
 AND l.old_upload_file_id=ANY(sqlc.arg(files)::text[]::uuid[])
 AND l.cleanup_requested_at IS NULL AND l.status='active' AND l.expires_at>now();

-- Hand expired/released protections to the normal file cleanup job in the
-- same transaction. It rechecks all live references before detaching keys.
-- name: QueueDeferredUpgradeCleanup :execrows
WITH due AS (
 SELECT l.old_upload_file_id
 FROM knowledge_fs_upgrade_file_leases l
 WHERE l.cleanup_requested_at IS NOT NULL AND NOT EXISTS(
  SELECT 1 FROM knowledge_fs_upgrade_file_leases b WHERE b.old_upload_file_id=l.old_upload_file_id
  AND b.status='active' AND b.expires_at>now())
 GROUP BY l.old_upload_file_id
 ORDER BY min(l.cleanup_requested_at),l.old_upload_file_id LIMIT sqlc.arg(batch)::int
), locked AS (
 SELECT l.id,j.tenant_id,j.old_dataset_id,l.old_upload_file_id
 FROM knowledge_fs_upgrade_file_leases l JOIN due d ON d.old_upload_file_id=l.old_upload_file_id
 JOIN knowledge_fs_upgrade_jobs j ON j.id=l.job_id
 WHERE l.cleanup_requested_at IS NOT NULL
 ORDER BY l.old_upload_file_id,l.id FOR UPDATE OF l
), detached AS (
 UPDATE knowledge_fs_upgrade_file_leases l SET cleanup_requested_at=NULL,updated_at=now(),
 status=CASE WHEN l.status='active' AND l.expires_at<=now() THEN 'expired' ELSE l.status END
 FROM locked k WHERE l.id=k.id AND l.cleanup_requested_at IS NOT NULL
 RETURNING k.tenant_id,k.old_dataset_id,k.old_upload_file_id
), files AS (
 SELECT DISTINCT ON (tenant_id,old_upload_file_id) tenant_id,old_dataset_id,old_upload_file_id
 FROM detached ORDER BY tenant_id,old_upload_file_id,old_dataset_id
)
INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,kind,details)
SELECT tenant_id,old_dataset_id,'files',jsonb_build_object('files',jsonb_agg(old_upload_file_id ORDER BY old_upload_file_id))
FROM files GROUP BY tenant_id,old_dataset_id;

-- name: DeleteLegacyEmbeddings :execrows
DELETE FROM embeddings e WHERE e.id IN (
 SELECT t.id FROM embeddings t WHERE t.created_at<sqlc.arg(cutoff)::timestamp
 ORDER BY t.created_at,t.id LIMIT 100 FOR UPDATE SKIP LOCKED
);
