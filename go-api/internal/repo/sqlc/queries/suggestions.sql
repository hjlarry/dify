-- name: SuggestedQuestionsContext :one
-- The requested message admits a conversation. The prompt follows the
-- newest branch, even when this request points to an older answer.
SELECT c.id::text AS conversation,
 (SELECT last_msg.id::text FROM messages last_msg WHERE last_msg.app_id=c.app_id AND last_msg.conversation_id=c.id
  ORDER BY last_msg.created_at DESC,last_msg.id DESC LIMIT 1)::text AS latest,
 coalesce(c.override_model_configs,'')::text AS overrides,
 coalesce(f.suggested_questions_after_answer,'')::text AS settings,
 (f.id IS NOT NULL)::boolean AS has_config,
 coalesce(w.features,'')::text AS features
FROM messages m JOIN conversations c ON c.app_id=m.app_id AND c.id=m.conversation_id
JOIN apps a ON a.id=c.app_id AND a.tenant_id=sqlc.arg(tenant)::text::uuid
LEFT JOIN app_model_configs f ON f.app_id=a.id AND f.id=CASE WHEN a.mode='agent' THEN a.app_model_config_id ELSE c.app_model_config_id END
LEFT JOIN workflows w ON a.mode='advanced-chat' AND w.app_id=a.id AND w.tenant_id=a.tenant_id
 AND ((sqlc.arg(debugger)::boolean AND w.version='draft') OR (NOT sqlc.arg(debugger)::boolean AND w.id=a.workflow_id AND w.version<>'draft'))
WHERE a.id=sqlc.arg(app)::text::uuid AND a.mode=sqlc.arg(mode_)::text AND a.status='normal'
 AND m.id=sqlc.arg(message)::text::uuid AND NOT c.is_deleted
 AND m.from_source=c.from_source AND m.from_account_id IS NOT DISTINCT FROM c.from_account_id AND m.from_end_user_id IS NOT DISTINCT FROM c.from_end_user_id
 AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
ORDER BY w.updated_at DESC LIMIT 1;

-- name: SuggestedAgentFeatures :one
-- A personal build draft takes precedence only for its debug conversation.
SELECT coalesce(d.config_snapshot,v.config_snapshot,bound.config_snapshot,pub.config_snapshot,'')::text AS soul,
 (a.id IS NOT NULL)::boolean AS has_agent
FROM conversations c JOIN apps app ON app.id=c.app_id AND app.tenant_id=sqlc.arg(tenant)::text::uuid
LEFT JOIN agents a ON a.tenant_id=app.tenant_id AND a.app_id=c.app_id AND a.status='active' AND a.agent_kind='dify_agent'
LEFT JOIN agent_debug_conversations x ON sqlc.arg(debugger)::boolean AND x.tenant_id=app.tenant_id AND x.app_id=c.app_id
 AND x.conversation_id=c.id AND x.account_id=c.from_account_id
LEFT JOIN agent_config_drafts d ON d.tenant_id=x.tenant_id AND d.agent_id=x.agent_id AND d.draft_type=x.draft_type
 AND ((x.draft_type='debug_build' AND d.account_id=x.account_id) OR (x.draft_type='draft' AND d.account_id IS NULL))
LEFT JOIN agent_workspace_bindings b ON b.id=c.agent_workspace_binding_id AND b.app_id=c.app_id AND b.tenant_id=app.tenant_id
LEFT JOIN agent_config_snapshots v ON b.agent_config_version_kind='snapshot' AND v.tenant_id=b.tenant_id AND v.agent_id=b.agent_id AND v.id=b.agent_config_version_id
LEFT JOIN agent_config_drafts bound ON b.agent_config_version_kind<>'snapshot' AND bound.tenant_id=b.tenant_id AND bound.agent_id=b.agent_id
 AND bound.id=b.agent_config_version_id AND (bound.account_id IS NULL OR bound.account_id=c.from_account_id)
LEFT JOIN agent_config_snapshots pub ON pub.tenant_id=a.tenant_id AND pub.agent_id=a.id AND pub.id=a.active_config_snapshot_id
WHERE c.id=sqlc.arg(conversation)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid AND app.mode='agent' AND NOT c.is_deleted
 AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
ORDER BY d.updated_at DESC NULLS LAST LIMIT 1;
