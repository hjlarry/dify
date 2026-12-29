-- name: ChatMemory :many
-- Anchor the window at this invocation so delayed jobs cannot see later turns.
SELECT m.id::text AS id,coalesce(m.parent_message_id::text,'')::text AS parent_id,m.query,m.answer,m.answer_tokens
FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
 JOIN messages root ON root.app_id=c.app_id AND root.conversation_id=c.id AND root.id=sqlc.arg(message_id)::text::uuid
WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND root.from_source='api' AND root.from_end_user_id=sqlc.arg(actor)::text::uuid AND root.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND root.from_source='console' AND root.from_account_id=sqlc.arg(actor)::text::uuid AND root.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid AND (m.created_at,m.id)<=(root.created_at,root.id)
ORDER BY m.created_at DESC,m.id DESC LIMIT sqlc.arg(window_size)::int;

-- name: RetrievedImages :many
-- Only allow bindings that still belong to the selected, enabled segment.
-- Direct generation supplies ids from the in-process retriever. Workflows
-- require recorded retrieval output from this run, including after a pause.
SELECT u.id::text AS id
FROM segment_attachment_bindings b
JOIN document_segments s ON s.id=b.segment_id AND s.tenant_id=b.tenant_id AND s.dataset_id=b.dataset_id AND s.document_id=b.document_id
JOIN documents d ON d.id=s.document_id AND d.tenant_id=s.tenant_id AND d.dataset_id=s.dataset_id
JOIN upload_files u ON u.id=b.attachment_id AND u.tenant_id=b.tenant_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.segment_id=sqlc.arg(segment)::text::uuid
 AND d.enabled AND NOT d.archived AND d.indexing_status='completed' AND s.enabled AND s.status='completed'
 AND (u.mime_type LIKE 'image/%' OR lower(u.extension) IN ('png','jpeg','jpg','gif','webp','bmp','svg','avif'))
 AND ((sqlc.arg(run_id)::text='' AND u.id=ANY(sqlc.arg(direct_ids)::text[]::uuid[])) OR EXISTS(
   SELECT 1 FROM workflow_node_executions n
   WHERE n.tenant_id=b.tenant_id AND n.app_id=sqlc.arg(app)::text::uuid
    AND n.workflow_run_id=nullif(sqlc.arg(run_id)::text,'')::uuid AND n.workflow_id=nullif(sqlc.arg(workflow)::text,'')::uuid
    AND n.node_type='knowledge-retrieval' AND n.status='succeeded'
    AND n.created_by=sqlc.arg(actor)::text::uuid AND replace(n.created_by_role,'_','-')=sqlc.arg(actor_role)::text
    AND nullif(n.outputs,'')::jsonb @> jsonb_build_object('result',jsonb_build_array(jsonb_build_object(
      'metadata',jsonb_build_object('_source','knowledge','dataset_id',b.dataset_id::text,'document_id',b.document_id::text,'segment_id',b.segment_id::text),
      'files',jsonb_build_array(jsonb_build_object('id',u.id::text)))))))
ORDER BY u.id;
