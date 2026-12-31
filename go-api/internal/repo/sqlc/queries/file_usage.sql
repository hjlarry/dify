-- name: FileUsageFilters :one
SELECT (sqlc.arg(file_id)::text='' OR EXISTS (SELECT 1 FROM upload_files WHERE id=nullif(sqlc.arg(file_id)::text,'')::uuid)
 OR EXISTS (SELECT 1 FROM tool_files WHERE id=nullif(sqlc.arg(file_id)::text,'')::uuid))::boolean AS found_id,
 (sqlc.arg(object_key)::text='' OR EXISTS (SELECT 1 FROM upload_files u WHERE u.key=sqlc.arg(object_key)::text AND NOT EXISTS (SELECT 1 FROM tool_files t WHERE t.id=u.id))
 OR EXISTS (SELECT 1 FROM tool_files WHERE file_key=sqlc.arg(object_key)::text))::boolean AS found_key;

-- name: FileUsageReport :one
-- Legacy diagnostics intentionally count every textual occurrence. The
-- reclamation checks use a separate catalog of owners and leases.
WITH columns_to_scan AS (
 SELECT 1 AS seq,'message_files.upload_file_id'::text AS src,id AS record_id,message_files.upload_file_id::text AS body FROM message_files
 UNION ALL
 SELECT 2 AS seq,'segment_attachment_bindings.attachment_id'::text AS src,id AS record_id,segment_attachment_bindings.attachment_id::text AS body FROM segment_attachment_bindings
 UNION ALL
 SELECT 3 AS seq,'documents.data_source_info'::text AS src,id AS record_id,documents.data_source_info::text AS body FROM documents
 UNION ALL
 SELECT 4 AS seq,'document_segments.content'::text AS src,id AS record_id,document_segments.content::text AS body FROM document_segments
 UNION ALL
 SELECT 5 AS seq,'messages.answer'::text AS src,id AS record_id,messages.answer::text AS body FROM messages
 UNION ALL
 SELECT 6 AS seq,'workflow_node_executions.inputs'::text AS src,id AS record_id,workflow_node_executions.inputs::text AS body FROM workflow_node_executions
 UNION ALL
 SELECT 7 AS seq,'workflow_node_executions.process_data'::text AS src,id AS record_id,workflow_node_executions.process_data::text AS body FROM workflow_node_executions
 UNION ALL
 SELECT 8 AS seq,'workflow_node_executions.outputs'::text AS src,id AS record_id,workflow_node_executions.outputs::text AS body FROM workflow_node_executions
 UNION ALL
 SELECT 9 AS seq,'conversations.introduction'::text AS src,id AS record_id,conversations.introduction::text AS body FROM conversations
 UNION ALL
 SELECT 10 AS seq,'conversations.system_instruction'::text AS src,id AS record_id,conversations.system_instruction::text AS body FROM conversations
 UNION ALL
 SELECT 11 AS seq,'accounts.avatar'::text AS src,id AS record_id,accounts.avatar::text AS body FROM accounts
 UNION ALL
 SELECT 12 AS seq,'apps.icon'::text AS src,id AS record_id,apps.icon::text AS body FROM apps
 UNION ALL
 SELECT 13 AS seq,'sites.icon'::text AS src,id AS record_id,sites.icon::text AS body FROM sites
 UNION ALL
 SELECT 14 AS seq,'messages.inputs'::text AS src,id AS record_id,messages.inputs::text AS body FROM messages
 UNION ALL
 SELECT 15 AS seq,'messages.message'::text AS src,id AS record_id,messages.message::text AS body FROM messages
), refs AS (
 SELECT c.seq,c.src,c.record_id,(r.m)[1] AS file_id,r.ordinality AS pos
 FROM columns_to_scan c
 CROSS JOIN LATERAL regexp_matches(c.body,'[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}','g') WITH ORDINALITY AS r(m,ordinality)
 WHERE c.src LIKE sqlc.arg(source_pattern)::text ESCAPE ''
), usages AS (
 SELECT r.seq,r.src,r.record_id,r.file_id,r.pos,coalesce('tool_files:'||t.file_key,'upload_files:'||u.key) AS storage_key
 FROM refs r LEFT JOIN tool_files t ON t.id=r.file_id::uuid LEFT JOIN upload_files u ON u.id=r.file_id::uuid
 WHERE (t.id IS NOT NULL OR u.id IS NOT NULL) AND r.file_id=lower(r.file_id)
 AND (sqlc.arg(file_id)::text='' OR r.file_id=sqlc.arg(file_id)::text)
), hits AS (
 SELECT * FROM usages WHERE right(storage_key,length(sqlc.arg(object_key)::text))=sqlc.arg(object_key)::text
), page AS (
 SELECT * FROM hits ORDER BY seq,record_id,pos LIMIT sqlc.arg(page_size)::bigint OFFSET sqlc.arg(page_offset)::bigint
)
SELECT (SELECT count(*) FROM hits)::bigint AS total,
 coalesce(jsonb_agg(jsonb_build_object('src',src,'record_id',record_id,'file_id',file_id,'key',storage_key)
 ORDER BY seq,record_id,pos),'[]'::jsonb)::jsonb AS items FROM page;
