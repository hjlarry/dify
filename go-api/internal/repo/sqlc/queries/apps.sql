-- name: LockApp :one
SELECT a.id::text AS app_id, a.mode, a.status, a.icon_type, coalesce(a.workflow_id::text,'')::text AS workflow_id,
       coalesce(a.app_model_config_id::text,'')::text AS config_id, coalesce(a.created_by::text,'')::text AS creator, a.name
FROM apps a
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
AND NOT EXISTS (SELECT 1 FROM go_hidden_agent_apps h WHERE h.tenant_id=a.tenant_id AND h.app_id=a.id)
FOR UPDATE;

-- name: AppIconOwned :one
SELECT id::text FROM upload_files
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(icon)::text::uuid FOR SHARE;

-- name: CreateApp :one
INSERT INTO apps(id,tenant_id,name,description,mode,icon_type,icon,icon_background,enable_site,enable_api,
                 created_by,updated_by,maintainer,use_icon_as_answer_icon,max_active_requests)
VALUES(coalesce(nullif(sqlc.arg(import_id)::text,'')::uuid,gen_random_uuid()),
       sqlc.arg(tenant)::text::uuid,sqlc.arg(name),sqlc.arg(description),sqlc.arg(mode)::text,sqlc.arg(icon_type),sqlc.arg(icon),sqlc.arg(icon_background),
       sqlc.arg(mode)::text<>'agent' AND NOT sqlc.arg(hold_access)::boolean,
       sqlc.arg(mode)::text<>'agent' AND NOT sqlc.arg(hold_access)::boolean,
       sqlc.arg(account)::text::uuid,sqlc.arg(account)::text::uuid,sqlc.arg(account)::text::uuid,
       sqlc.arg(use_icon_as_answer_icon),sqlc.narg(max_active_requests)::integer)
RETURNING id::text;

-- name: CreateAppSite :execrows
INSERT INTO sites(app_id,title,icon_type,icon,icon_background,default_language,customize_token_strategy,code,custom_disclaimer,created_by,updated_by)
SELECT a.id,a.name,a.icon_type,a.icon,a.icon_background,CASE WHEN u.interface_language=ANY(sqlc.arg(languages)::text[]) THEN u.interface_language ELSE 'en-US' END,
       'not_allow',sqlc.arg(code)::text,'',a.created_by,a.updated_by
FROM apps a JOIN accounts u ON u.id=sqlc.arg(account)::text::uuid
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND NOT EXISTS(SELECT 1 FROM sites s WHERE s.app_id=a.id)
 AND NOT EXISTS(SELECT 1 FROM sites s WHERE s.code=sqlc.arg(code)::text);

-- name: UpdateApp :exec
UPDATE apps SET
    name=coalesce(sqlc.narg(name)::text,name),
    description=coalesce(sqlc.narg(description)::text,description),
    icon_type=coalesce(sqlc.narg(icon_type)::text,icon_type),
    icon=CASE WHEN sqlc.arg(update_icon)::boolean THEN sqlc.narg(icon)::text ELSE icon END,
    icon_background=CASE WHEN sqlc.arg(update_icon)::boolean THEN sqlc.narg(icon_background)::text ELSE icon_background END,
    use_icon_as_answer_icon=coalesce(sqlc.narg(use_icon_as_answer_icon)::boolean,use_icon_as_answer_icon),
    max_active_requests=coalesce(sqlc.narg(max_active_requests)::integer,max_active_requests),
    enable_api=coalesce(sqlc.narg(enable_api)::boolean,enable_api),
    enable_site=coalesce(sqlc.narg(enable_site)::boolean,enable_site),
    updated_by=sqlc.arg(account)::text::uuid,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(app)::text::uuid;

-- name: StarApp :exec
INSERT INTO app_stars(id,tenant_id,account_id,app_id)
SELECT sqlc.arg(id)::text::uuid,a.tenant_id,sqlc.arg(account)::text::uuid,a.id FROM apps a
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
ON CONFLICT (tenant_id,account_id,app_id) DO NOTHING;

-- name: UnstarApp :exec
DELETE FROM app_stars WHERE app_id=sqlc.arg(app)::text::uuid
AND tenant_id=sqlc.arg(tenant)::text::uuid AND account_id=sqlc.arg(account)::text::uuid;

-- name: DeleteApp :execrows
WITH target AS (
  SELECT id,tenant_id FROM apps WHERE id=sqlc.arg(app)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
), unpublish AS (
  DELETE FROM tool_published_apps t USING target a WHERE t.app_id=a.id
), remove_providers AS (
  DELETE FROM tool_workflow_providers p USING target a WHERE p.app_id=a.id AND p.tenant_id=a.tenant_id
  RETURNING p.id
), remove_tool_labels AS (
  DELETE FROM tool_label_bindings b USING remove_providers p WHERE b.tool_type='workflow' AND b.tool_id=p.id::text
), remove_keys AS (
  DELETE FROM api_tokens k USING target a WHERE k.app_id=a.id AND k.type='app' AND (k.tenant_id IS NULL OR k.tenant_id=a.tenant_id)
), remove_grants AS (
  DELETE FROM resource_access_tokens_relation r USING target a, resource_access_tokens t
  WHERE r.app_id=a.id AND t.id=r.token_id AND t.tenant_id=a.tenant_id
), remove_mcp AS (
  DELETE FROM app_mcp_servers s USING target a WHERE s.app_id=a.id AND s.tenant_id=a.tenant_id
), remove_sites AS (
  DELETE FROM sites s USING target a WHERE s.app_id=a.id
), remove_stars AS (
  DELETE FROM app_stars s USING target a WHERE s.tenant_id=a.tenant_id AND s.app_id=a.id
), remove_tags AS (
  DELETE FROM tag_bindings b USING target a,tags t WHERE b.tenant_id=a.tenant_id AND b.target_id=a.id
  AND t.id=b.tag_id AND t.type='app' AND t.tenant_id=a.tenant_id
)
DELETE FROM apps WHERE id=sqlc.arg(app)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: WorkspaceDefaultLLM :one
SELECT provider_name,model_name FROM tenant_default_models
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND model_type='llm';

-- name: CreateModelConfig :one
INSERT INTO app_model_configs(app_id,created_by,updated_by,opening_statement,suggested_questions,model,
    user_input_form,pre_prompt,agent_mode,suggested_questions_after_answer,speech_to_text,
    sensitive_word_avoidance,retriever_resource,dataset_query_variable,prompt_type,chat_prompt_config,
    completion_prompt_config,dataset_configs,file_upload,text_to_speech)
SELECT a.id,sqlc.arg(account)::text::uuid,sqlc.arg(account)::text::uuid,
    sqlc.arg(config)::jsonb->>'opening_statement',sqlc.arg(config)::jsonb->>'suggested_questions',sqlc.arg(config)::jsonb->>'model',
    sqlc.arg(config)::jsonb->>'user_input_form',sqlc.arg(config)::jsonb->>'pre_prompt',sqlc.arg(config)::jsonb->>'agent_mode',
    sqlc.arg(config)::jsonb->>'suggested_questions_after_answer',
    sqlc.arg(config)::jsonb->>'speech_to_text',sqlc.arg(config)::jsonb->>'sensitive_word_avoidance',sqlc.arg(config)::jsonb->>'retriever_resource',
    sqlc.arg(config)::jsonb->>'dataset_query_variable',coalesce(sqlc.arg(config)::jsonb->>'prompt_type','simple'),
    sqlc.arg(config)::jsonb->>'chat_prompt_config',sqlc.arg(config)::jsonb->>'completion_prompt_config',sqlc.arg(config)::jsonb->>'dataset_configs',
    sqlc.arg(config)::jsonb->>'file_upload',sqlc.arg(config)::jsonb->>'text_to_speech'
FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
RETURNING id::text;

-- name: LinkModelConfig :execrows
UPDATE apps a SET app_model_config_id=m.id,updated_at=now(),updated_by=sqlc.arg(account)::text::uuid
FROM app_model_configs m WHERE m.app_id=a.id AND m.id=sqlc.arg(config)::text::uuid
AND a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: ListAppKeys :many
SELECT k.id::text AS id,k.type,k.token,k.created_at,k.last_used_at
FROM api_tokens k JOIN apps a ON a.id=k.app_id
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
AND k.type='app' AND (k.tenant_id IS NULL OR k.tenant_id=a.tenant_id) ORDER BY k.created_at,k.id;

-- name: CreateAppKey :one
INSERT INTO api_tokens(tenant_id,app_id,type,token)
SELECT a.tenant_id,a.id,'app',sqlc.arg(token) FROM apps a
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
RETURNING id::text,type,token,created_at;

-- name: DeleteAppKey :one
DELETE FROM api_tokens k USING apps a WHERE k.id=sqlc.arg(key_id)::text::uuid
AND a.id=sqlc.arg(app)::text::uuid AND k.app_id=a.id AND a.tenant_id=sqlc.arg(tenant)::text::uuid
AND k.type='app' AND (k.tenant_id IS NULL OR k.tenant_id=a.tenant_id)
RETURNING k.token;

-- name: ConsoleAppMode :one
SELECT a.mode FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.status='normal'
 AND NOT EXISTS (SELECT 1 FROM go_hidden_agent_apps h WHERE h.tenant_id=a.tenant_id AND h.app_id=a.id);
