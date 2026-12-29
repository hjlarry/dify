-- name: LockSiteSettings :one
SELECT s.id::text AS site,s.icon_type,s.icon FROM sites s JOIN apps a ON a.id=s.app_id
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY s.created_at,s.id LIMIT 1 FOR UPDATE OF s;

-- name: WriteSiteSettings :one
UPDATE sites s SET
 title=coalesce(sqlc.narg(title)::text,s.title),
 icon_type=coalesce(sqlc.narg(icon_type)::text,s.icon_type),
 icon=coalesce(sqlc.narg(icon)::text,s.icon),
 icon_background=coalesce(sqlc.narg(icon_background)::text,s.icon_background),
 description=coalesce(sqlc.narg(description)::text,s.description),
 default_language=coalesce(sqlc.narg(default_language)::text,s.default_language),
 chat_color_theme=coalesce(sqlc.narg(chat_color_theme)::text,s.chat_color_theme),
 chat_color_theme_inverted=coalesce(sqlc.narg(chat_color_theme_inverted)::boolean,s.chat_color_theme_inverted),
 customize_domain=coalesce(sqlc.narg(customize_domain)::text,s.customize_domain),
 copyright=coalesce(sqlc.narg(copyright)::text,s.copyright),
 privacy_policy=coalesce(sqlc.narg(privacy_policy)::text,s.privacy_policy),
 input_placeholder=coalesce(sqlc.narg(input_placeholder)::text,s.input_placeholder),
 custom_disclaimer=coalesce(sqlc.narg(custom_disclaimer)::text,s.custom_disclaimer),
 customize_token_strategy=coalesce(sqlc.narg(customize_token_strategy)::text,s.customize_token_strategy),
 prompt_public=coalesce(sqlc.narg(prompt_public)::boolean,s.prompt_public),
 show_workflow_steps=coalesce(sqlc.narg(show_workflow_steps)::boolean,s.show_workflow_steps),
 use_icon_as_answer_icon=coalesce(sqlc.narg(use_icon_as_answer_icon)::boolean,s.use_icon_as_answer_icon),
 code=coalesce(sqlc.narg(new_code)::text,s.code),updated_by=sqlc.arg(account)::text::uuid,updated_at=now()
FROM apps a
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND s.id=sqlc.arg(site)::text::uuid AND s.app_id=a.id
 AND (sqlc.narg(new_code)::text IS NULL OR NOT EXISTS(SELECT 1 FROM sites WHERE code=sqlc.narg(new_code)::text))
RETURNING json_build_object(
 'app_id',s.app_id,'access_token',s.code,'code',s.code,'title',s.title,'icon',s.icon,'icon_background',s.icon_background,
 'description',s.description,'default_language',s.default_language,'customize_domain',s.customize_domain,
 'copyright',s.copyright,'privacy_policy',s.privacy_policy,'input_placeholder',s.input_placeholder,
 'custom_disclaimer',s.custom_disclaimer,'customize_token_strategy',s.customize_token_strategy,
 'prompt_public',s.prompt_public,'show_workflow_steps',s.show_workflow_steps,'use_icon_as_answer_icon',s.use_icon_as_answer_icon
)::json AS site_data;
