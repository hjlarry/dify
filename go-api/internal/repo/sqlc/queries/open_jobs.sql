-- name: OpenJobReply :one
-- Moderation may answer a chatflow with a message but no workflow run.
SELECT m.id::text AS id, m.conversation_id::text AS conversation, m.answer,
       coalesce(m.workflow_run_id IS NULL OR m.status='error' OR
              (m.status='normal' AND m.provider_response_latency>0),false)::boolean AS saved
FROM messages m JOIN conversations c ON c.app_id=m.app_id AND c.id=m.conversation_id
JOIN apps a ON a.id=m.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND NOT c.is_deleted
 AND ((sqlc.arg(run_id)::text<>'' AND m.workflow_run_id=nullif(sqlc.arg(run_id)::text,'')::uuid)
   OR (sqlc.arg(run_id)::text='' AND m.workflow_run_id IS NULL AND m.id=nullif(sqlc.arg(message_id)::text,'')::uuid))
 AND c.from_source=m.from_source
 AND ((sqlc.arg(actor_role)::text='account' AND c.from_source='console'
        AND c.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_account_id=c.from_account_id
        AND m.from_end_user_id IS NULL AND c.from_end_user_id IS NULL)
   OR (sqlc.arg(actor_role)::text='end-user' AND c.from_source='api'
        AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id=c.from_end_user_id
        AND m.from_account_id IS NULL AND c.from_account_id IS NULL))
ORDER BY m.created_at,m.id LIMIT 1;

-- name: OpenJobStalled :one
-- A resumed phase gets a fresh time limit. A pending pause has no running clock.
SELECT coalesce(CASE WHEN p.id IS NULL THEN r.created_at ELSE p.resumed_at END < sqlc.arg(before_)::timestamp,false)::boolean AS stalled
FROM workflow_runs r LEFT JOIN workflow_pauses p ON p.workflow_run_id=r.id AND p.workflow_id=r.workflow_id
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid AND r.id=sqlc.arg(run_id)::text::uuid
AND r.created_by=sqlc.arg(actor)::text::uuid AND replace(r.created_by_role,'_','-')=sqlc.arg(actor_role)::text
AND r.status IN ('running','scheduled') ORDER BY p.created_at DESC LIMIT 1;
