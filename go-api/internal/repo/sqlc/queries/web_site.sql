-- name: SharedSite :one
SELECT a.enable_site,t.plan,coalesce(t.custom_config,'')::text AS custom_config,a.mode,
 coalesce(m.agent_mode,'')::text AS agent_mode,
 json_build_object('title',s.title,'chat_color_theme',s.chat_color_theme,
   'chat_color_theme_inverted',s.chat_color_theme_inverted,'icon_type',s.icon_type,'icon',s.icon,
   'icon_background',s.icon_background,'description',s.description,'copyright',s.copyright,
   'privacy_policy',s.privacy_policy,'input_placeholder',s.input_placeholder,'custom_disclaimer',s.custom_disclaimer,
   'default_language',s.default_language,'prompt_public',s.prompt_public,'show_workflow_steps',s.show_workflow_steps,
   'use_icon_as_answer_icon',s.use_icon_as_answer_icon)::json AS settings
FROM sites s JOIN apps a ON a.id=s.app_id JOIN tenants t ON t.id=a.tenant_id
LEFT JOIN app_model_configs m ON a.mode='chat' AND m.id=a.app_model_config_id AND m.app_id=a.id
WHERE t.status<>'archive' AND t.id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND (sqlc.arg(form_link)::boolean OR (
  s.id=nullif(sqlc.arg(site)::text,'')::uuid AND s.code=sqlc.arg(code)::text
  AND a.enable_site AND a.status='normal' AND s.status='normal'
  AND coalesce(a.app_model_config_id::text,'')=sqlc.arg(model_config)::text))
ORDER BY s.created_at,s.id LIMIT 1;

-- name: UpgradeLegacyAgentMode :execrows
UPDATE apps SET mode='agent-chat'
WHERE id=sqlc.arg(app)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND app_model_config_id=sqlc.arg(model_config)::text::uuid AND mode='chat'
 AND status='normal' AND enable_site;

-- name: SharedDefinition :one
SELECT a.mode,coalesce((SELECT s.default_language FROM sites s WHERE s.app_id=a.id AND s.id=nullif(sqlc.arg(site)::text,'')::uuid),'en-US')::text AS site_language,
 coalesce(w.graph,'')::text AS graph,coalesce(w.features,'')::text AS features,
 coalesce((SELECT c.config_snapshot
    FROM agents g JOIN agent_config_snapshots c ON c.id=g.active_config_snapshot_id AND c.agent_id=g.id AND c.tenant_id=g.tenant_id
    JOIN agent_config_revisions r ON r.tenant_id=g.tenant_id AND r.agent_id=g.id AND r.current_snapshot_id=c.id
    WHERE a.mode='agent' AND g.tenant_id=a.tenant_id AND g.app_id=a.id AND g.scope='roster'
     AND g.source IN ('agent_app','imported') AND g.status='active'
     AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')
    LIMIT 1),'')::text AS agent,
 CASE WHEN m.id IS NULL THEN NULL ELSE json_build_object(
  'opening_statement',m.opening_statement,'suggested_questions',m.suggested_questions,
  'suggested_questions_after_answer',m.suggested_questions_after_answer,
  'retriever_resource',m.retriever_resource,
  'sensitive_word_avoidance',m.sensitive_word_avoidance,'file_upload',m.file_upload,
  'user_input_form',m.user_input_form,'agent_mode',m.agent_mode) END::json AS model
FROM apps a
LEFT JOIN workflows w ON a.mode IN ('workflow','advanced-chat') AND w.id=a.workflow_id AND w.app_id=a.id
 AND w.tenant_id=a.tenant_id AND w.version<>'draft'
LEFT JOIN app_model_configs m ON a.mode IN ('chat','agent-chat','agent') AND m.id=a.app_model_config_id AND m.app_id=a.id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND a.status='normal' AND (
  sqlc.arg(plugin)::boolean OR (sqlc.arg(service)::boolean AND a.enable_api)
  OR (NOT sqlc.arg(service)::boolean AND a.enable_site AND EXISTS(
    SELECT 1 FROM sites s WHERE s.id=nullif(sqlc.arg(site)::text,'')::uuid AND s.app_id=a.id
     AND s.code=sqlc.arg(code)::text AND s.status='normal')))
 AND coalesce(a.workflow_id::text,'')=sqlc.arg(workflow)::text
 AND coalesce(a.app_model_config_id::text,'')=sqlc.arg(model_config)::text;

-- name: SharedToolIcons :many
SELECT id::text,icon FROM tool_api_providers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: FindConnectionRevision :one
SELECT id::text FROM end_user_connection_revisions
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND fingerprint=sqlc.arg(fingerprint);

-- name: ReadConnectionRevision :one
SELECT snapshot, fingerprint FROM end_user_connection_revisions
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND id=sqlc.arg(revision)::text::uuid;

-- name: AddConnectionRevision :exec
INSERT INTO end_user_connection_revisions(id,tenant_id,app_id,fingerprint,snapshot)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(fingerprint),sqlc.arg(snapshot))
ON CONFLICT(tenant_id,app_id,fingerprint) DO NOTHING;

-- name: PluginApp :one
SELECT a.mode,a.name,a.max_active_requests,coalesce(a.maintainer::text,'')::text AS owner_id,
 coalesce(a.workflow_id::text,'')::text AS workflow_id,
 coalesce(a.app_model_config_id::text,'')::text AS model_config_id
FROM apps a
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.status='normal' AND a.mode IN ('workflow','advanced-chat','chat','agent-chat')
 AND NOT EXISTS (SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.backing_app_id=a.id AND g.scope='workflow_only');
