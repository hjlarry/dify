-- name: SharedSite :one
SELECT t.plan,coalesce(t.custom_config,'')::text AS custom_config,a.mode,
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
 AND s.id=sqlc.arg(site)::text::uuid AND s.code=sqlc.arg(code)::text
 AND a.enable_site AND a.status='normal' AND s.status='normal'
 AND coalesce(a.app_model_config_id::text,'')=sqlc.arg(model_config)::text;

-- name: UpgradeLegacyAgentMode :execrows
UPDATE apps SET mode='agent-chat'
WHERE id=sqlc.arg(app)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND app_model_config_id=sqlc.arg(model_config)::text::uuid AND mode='chat'
 AND status='normal' AND enable_site;
