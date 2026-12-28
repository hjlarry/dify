-- name: ImportSite :execrows
UPDATE sites s SET
    title=CASE WHEN p.settings ? 'title' THEN (p.settings->>'title') ELSE s.title END,
    description=CASE WHEN p.settings ? 'description' THEN (p.settings->>'description') ELSE s.description END,
    icon_type=CASE WHEN p.settings ? 'icon_type' THEN (p.settings->>'icon_type') ELSE s.icon_type END,
    icon=CASE WHEN p.settings ? 'icon' THEN (p.settings->>'icon') ELSE s.icon END,
    icon_background=CASE WHEN p.settings ? 'icon_background' THEN (p.settings->>'icon_background') ELSE s.icon_background END,
    default_language=CASE WHEN p.settings ? 'default_language' THEN (p.settings->>'default_language') ELSE s.default_language END,
    chat_color_theme=CASE WHEN p.settings ? 'chat_color_theme' THEN (p.settings->>'chat_color_theme') ELSE s.chat_color_theme END,
    chat_color_theme_inverted=CASE WHEN p.settings ? 'chat_color_theme_inverted' THEN (p.settings->>'chat_color_theme_inverted')::boolean ELSE s.chat_color_theme_inverted END,
    copyright=CASE WHEN p.settings ? 'copyright' THEN (p.settings->>'copyright') ELSE s.copyright END,
    privacy_policy=CASE WHEN p.settings ? 'privacy_policy' THEN (p.settings->>'privacy_policy') ELSE s.privacy_policy END,
    input_placeholder=CASE WHEN p.settings ? 'input_placeholder' THEN (p.settings->>'input_placeholder') ELSE s.input_placeholder END,
    custom_disclaimer=CASE WHEN p.settings ? 'custom_disclaimer' THEN (p.settings->>'custom_disclaimer') ELSE s.custom_disclaimer END,
    show_workflow_steps=CASE WHEN p.settings ? 'show_workflow_steps' THEN (p.settings->>'show_workflow_steps')::boolean ELSE s.show_workflow_steps END,
    use_icon_as_answer_icon=CASE WHEN p.settings ? 'use_icon_as_answer_icon' THEN (p.settings->>'use_icon_as_answer_icon')::boolean ELSE s.use_icon_as_answer_icon END,
    updated_at=now(),updated_by=sqlc.arg(account)::text::uuid
FROM (SELECT sqlc.arg(config)::jsonb AS settings) AS p, apps a
WHERE s.app_id=a.id AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid;

-- name: ClearAppDraftVariables :exec
DELETE FROM workflow_draft_variables v USING apps a
WHERE v.app_id=a.id AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid;
