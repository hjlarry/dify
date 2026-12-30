-- name: EnqueueConversationDeletion :exec
INSERT INTO go_conversation_deletions(tenant_id,app_id,conversation_id)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(conversation)::text::uuid)
ON CONFLICT DO NOTHING;

-- name: RecoverConversationDeletions :execrows
INSERT INTO go_conversation_deletions(tenant_id,app_id,conversation_id)
SELECT a.tenant_id,c.app_id,c.id FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE c.is_deleted IS TRUE
 AND NOT EXISTS(SELECT 1 FROM go_conversation_deletions j WHERE j.conversation_id=c.id)
ORDER BY c.updated_at,c.id LIMIT sqlc.arg(batch)::int
ON CONFLICT DO NOTHING;

-- name: ClaimConversationDeletion :one
WITH next AS (
 SELECT conversation_id FROM go_conversation_deletions WHERE available_at<=now()
 ORDER BY available_at,conversation_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE go_conversation_deletions j SET lease=sqlc.arg(token)::text::uuid,
 available_at=now()+interval '5 minutes',attempt=least(j.attempt+1,6)
FROM next n WHERE n.conversation_id=j.conversation_id
RETURNING j.tenant_id::text AS tenant,j.app_id::text AS app,j.conversation_id::text AS conversation;

-- name: LockConversationDeletion :one
SELECT j.object_keys,(j.object_keys IS NOT NULL)::boolean AS detached
FROM go_conversation_deletions j
WHERE j.conversation_id=sqlc.arg(conversation)::text::uuid AND j.lease=sqlc.arg(token)::text::uuid
 AND j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid
 AND j.available_at>clock_timestamp()
FOR UPDATE;

-- name: StageConversationObjects :execrows
UPDATE go_conversation_deletions SET object_keys=sqlc.arg(object_keys)::text[]
WHERE conversation_id=sqlc.arg(conversation)::text::uuid AND lease=sqlc.arg(token)::text::uuid;

-- name: RetryConversationDeletion :execrows
UPDATE go_conversation_deletions SET lease=NULL,
 available_at=now()+make_interval(secs=>least(600,30*(1<<greatest(attempt-1,0))))
WHERE conversation_id=sqlc.arg(conversation)::text::uuid AND lease=sqlc.arg(token)::text::uuid;

-- name: FinishConversationDeletion :execrows
DELETE FROM go_conversation_deletions WHERE conversation_id=sqlc.arg(conversation)::text::uuid
 AND lease=sqlc.arg(token)::text::uuid AND object_keys IS NOT NULL;

-- name: LockConversationOwner :one
SELECT c.is_deleted FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE c.id=sqlc.arg(conversation)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
FOR UPDATE OF c FOR SHARE OF a;

-- name: StopDeletedMessageTasks :execrows
UPDATE go_message_tasks t SET stopping=true FROM messages m
WHERE t.message_id=m.id AND m.conversation_id=sqlc.arg(conversation)::text::uuid
 AND t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid AND m.app_id=t.app_id
 AND t.expires_at>clock_timestamp();

-- name: DeletedConversationJobs :many
SELECT j.run_id::text AS run_id
FROM go_workflow_jobs j JOIN workflow_runs r ON r.id=j.run_id AND r.app_id=j.app_id AND r.tenant_id=j.tenant_id
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid AND j.state<>'finished'
 AND EXISTS(SELECT 1 FROM messages m WHERE m.app_id=j.app_id AND m.workflow_run_id=j.run_id
   AND m.conversation_id=sqlc.arg(conversation)::text::uuid
   AND ((m.from_account_id=r.created_by AND r.created_by_role='account')
     OR (m.from_end_user_id=r.created_by AND replace(r.created_by_role,'_','-')='end-user')))
ORDER BY j.run_id FOR UPDATE OF j;

-- Keep shared tool records reachable. A key shared by two rows is eligible
-- only once there is a single remaining owner.
-- name: DetachConversationTools :many
DELETE FROM tool_files t
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.conversation_id=sqlc.arg(conversation)::text::uuid
 AND NOT EXISTS(SELECT 1 FROM agent_call_files d WHERE d.tenant_id=t.tenant_id AND d.file_id=t.id)
 AND NOT EXISTS(SELECT 1 FROM message_files f WHERE f.upload_file_id=t.id)
 AND NOT EXISTS(SELECT 1 FROM upload_files f WHERE f.key=t.file_key)
 AND NOT EXISTS(SELECT 1 FROM tool_files o WHERE o.file_key=t.file_key AND o.id<>t.id)
RETURNING t.file_key;

-- name: DeleteConversationMessages :exec
WITH batch AS (
 SELECT id FROM messages WHERE app_id=sqlc.arg(app)::text::uuid AND conversation_id=sqlc.arg(conversation)::text::uuid
), tasks AS (
 DELETE FROM go_message_tasks WHERE message_id IN (SELECT id FROM batch)
), chains AS (
 DELETE FROM message_chains WHERE message_id IN (SELECT id FROM batch)
), thoughts AS (
 DELETE FROM message_agent_thoughts WHERE message_id IN (SELECT id FROM batch)
), files AS (
 DELETE FROM message_files WHERE message_id IN (SELECT id FROM batch)
), feedback AS (
 DELETE FROM message_feedbacks WHERE app_id=sqlc.arg(app)::text::uuid AND conversation_id=sqlc.arg(conversation)::text::uuid
), retrieval AS (
 DELETE FROM dataset_retriever_resources WHERE message_id IN (SELECT id FROM batch)
), extra AS (
 DELETE FROM execution_extra_contents WHERE message_id IN (SELECT id FROM batch)
)
DELETE FROM messages WHERE id IN (SELECT id FROM batch);

-- name: LockConversationForms :many
SELECT id::text AS form_id FROM human_input_forms
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND conversation_id=sqlc.arg(conversation)::text::uuid
ORDER BY id FOR UPDATE;

-- name: LockConversationRecipients :exec
SELECT id FROM human_input_form_recipients WHERE form_id=ANY(sqlc.arg(forms)::text[]::uuid[])
ORDER BY form_id,id FOR UPDATE;

-- name: LockConversationUploadTokens :exec
SELECT id FROM human_input_form_upload_tokens WHERE form_id=ANY(sqlc.arg(forms)::text[]::uuid[])
ORDER BY form_id,id FOR UPDATE;

-- name: DeleteConversationForms :many
WITH mail AS (
 DELETE FROM go_workflow_form_mail WHERE recipient_id IN (SELECT id FROM human_input_form_recipients WHERE form_id=ANY(sqlc.arg(forms)::text[]::uuid[]))
), recipients AS (
 DELETE FROM human_input_form_recipients WHERE form_id=ANY(sqlc.arg(forms)::text[]::uuid[])
), deliveries AS (
 DELETE FROM human_input_form_deliveries WHERE form_id=ANY(sqlc.arg(forms)::text[]::uuid[])
), tokens AS (
 DELETE FROM human_input_form_upload_tokens WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND form_id=ANY(sqlc.arg(forms)::text[]::uuid[])
), extra AS (
 DELETE FROM execution_extra_contents WHERE form_id=ANY(sqlc.arg(forms)::text[]::uuid[])
), forms AS (
 DELETE FROM human_input_forms WHERE id=ANY(sqlc.arg(forms)::text[]::uuid[])
)
DELETE FROM human_input_form_upload_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND form_id=ANY(sqlc.arg(forms)::text[]::uuid[])
RETURNING upload_file_id::text AS file_id;

-- name: RemoveDeletedConversation :execrows
WITH variables AS (
 DELETE FROM tool_conversation_variables WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND conversation_id=sqlc.arg(conversation)::text::uuid
), app_variables AS (
 DELETE FROM workflow_conversation_variables WHERE app_id=sqlc.arg(app)::text::uuid AND conversation_id=sqlc.arg(conversation)::text::uuid
), debug AS (
 DELETE FROM agent_debug_conversations WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND conversation_id=sqlc.arg(conversation)::text::uuid
)
DELETE FROM conversations WHERE id=sqlc.arg(conversation)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND is_deleted IS TRUE;
