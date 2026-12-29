-- name: OwnedMessageCursor :one
SELECT m.created_at FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.id=sqlc.arg(message_id)::text::uuid;

-- name: MessagePage :many
SELECT m.id::text AS id,m.query,m.answer,m.inputs::text AS inputs,m.created_at,
 coalesce(m.parent_message_id::text,'')::text AS parent_id,
 m.message_tokens,m.answer_tokens,m.provider_response_latency,coalesce(m.total_price::text,'')::text AS total_price,
 m.currency,m.status,m.error,coalesce(m.message_metadata,'')::text AS metadata,
 coalesce((SELECT f.rating FROM message_feedbacks f WHERE f.message_id=m.id AND f.conversation_id=m.conversation_id AND f.app_id=m.app_id
   AND f.from_source='user' AND f.from_end_user_id=m.from_end_user_id ORDER BY f.created_at DESC,f.id DESC LIMIT 1),'')::text AS feedback
FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid
 AND (sqlc.arg(cursor_id)::text='' OR
   (m.created_at,m.id)<(sqlc.arg(cursor_time)::timestamp,nullif(sqlc.arg(cursor_id)::text,'')::uuid))
ORDER BY m.created_at DESC,m.id DESC LIMIT sqlc.arg(limit_)::int;

-- name: MessagePageFiles :many
SELECT f.id::text AS id,f.message_id::text AS message_id,f.type,f.transfer_method,f.belongs_to,
 coalesce(f.url,'')::text AS source_url,coalesce(f.upload_file_id::text,'')::text AS file_id,
 coalesce(u.name,t.name,'')::text AS filename,coalesce(u.mime_type,t.mimetype,'')::text AS media,
 coalesce(u.size,t.size,-1)::int AS size,
 (u.id IS NOT NULL OR t.id IS NOT NULL)::boolean AS found
FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
 JOIN message_files f ON f.message_id=m.id
 LEFT JOIN upload_files u ON f.transfer_method<>'tool_file' AND u.id=f.upload_file_id AND u.tenant_id=a.tenant_id
 LEFT JOIN tool_files t ON f.transfer_method='tool_file' AND t.id=f.upload_file_id AND t.tenant_id=a.tenant_id AND t.agent_run_id IS NULL
WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND ((sqlc.arg(console_view)::boolean AND sqlc.arg(actor_role)::text='account') OR (NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))))
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.id=ANY(sqlc.arg(messages)::text[]::uuid[])
ORDER BY f.created_at,f.id;

-- name: MessagePageThoughts :many
SELECT t.id::text AS id,t.message_id::text AS message_id,coalesce(t.message_chain_id::text,'')::text AS chain,
 t.position,t.thought,t.answer,t.tool,t.tool_input,t.created_at,t.observation,t.tokens,
 coalesce(t.message_files,'')::text AS files,t.tool_labels_str,t.tool_meta_str,coalesce(t.tool_process_data,'')::text AS process
FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
 JOIN message_agent_thoughts t ON t.message_id=m.id
WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND ((sqlc.arg(console_view)::boolean AND sqlc.arg(actor_role)::text='account') OR (NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))))
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.id=ANY(sqlc.arg(messages)::text[]::uuid[])
ORDER BY t.message_id,t.position,t.created_at,t.id;

-- name: MessagePageForms :many
SELECT m.id::text AS message_id,f.id::text AS form_id,f.workflow_run_id::text AS run_id,
 f.node_id,f.form_definition,f.rendered_content,f.expiration_time,
 (f.submitted_at IS NOT NULL OR f.status='submitted')::boolean AS submitted,
 coalesce(f.selected_action_id,'')::text AS action,coalesce(f.submitted_data,'{}')::text AS submitted_data,
 coalesce((SELECT r.access_token FROM human_input_form_recipients r
    WHERE r.form_id=f.id AND r.recipient_type IN ('console','standalone_web_app')
      AND (r.recipient_type<>'console' OR sqlc.arg(console)::boolean)
      AND f.status='waiting' AND f.submitted_at IS NULL AND f.expiration_time>now() AT TIME ZONE 'UTC'
      AND r.access_token<>'' ORDER BY r.recipient_type,r.created_at,r.id LIMIT 1),'')::text AS form_token
FROM messages m JOIN execution_extra_contents e ON e.message_id=m.id AND e.workflow_run_id=m.workflow_run_id
JOIN human_input_forms f ON f.id=e.form_id AND f.workflow_run_id=e.workflow_run_id AND f.app_id=m.app_id
WHERE m.app_id=sqlc.arg(app)::text::uuid AND m.conversation_id=sqlc.arg(conversation)::text::uuid
 AND f.tenant_id=sqlc.arg(tenant)::text::uuid AND (f.conversation_id IS NULL OR f.conversation_id=m.conversation_id)
 AND f.form_kind='runtime' AND m.id=ANY(sqlc.arg(messages)::text[]::uuid[]) AND e.type='human_input'
ORDER BY e.created_at,e.id;
