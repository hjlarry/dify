-- name: AgentCopyOrigin :one
SELECT a.id::text AS app,coalesce(v.id::text,'')::text AS version,coalesce(v.config_snapshot,'')::text AS config,g.active_config_is_published,
 json_build_object('name',a.name,'description',a.description,'role',g.role,'icon',a.icon,
  'icon_type',a.icon_type,'icon_background',a.icon_background,'use_icon_as_answer_icon',a.use_icon_as_answer_icon,
  'max_active_requests',a.max_active_requests)::text AS metadata
FROM agents g JOIN apps a ON a.tenant_id=g.tenant_id AND g.app_id=a.id
LEFT JOIN agent_config_snapshots v ON v.tenant_id=g.tenant_id AND v.agent_id=g.id AND v.id=g.active_config_snapshot_id
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid
 AND g.scope='roster' AND g.source IN ('agent_app','imported') AND g.status='active' AND g.agent_kind='dify_agent'
 AND a.mode='agent' AND a.status='normal'
FOR SHARE OF a,g;

-- name: UsedAgentNames :many
SELECT name FROM agents WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND scope='roster' AND status='active' AND name=ANY(sqlc.arg(names)::text[]);

-- name: CopyRosterSettings :execrows
WITH app AS (
 UPDATE apps d SET api_rph=s.api_rph,api_rpm=s.api_rpm,tracing=s.tracing
 FROM apps s WHERE d.id=sqlc.arg(target_app)::text::uuid AND s.id=sqlc.arg(source_app)::text::uuid
 AND d.tenant_id=sqlc.arg(tenant)::text::uuid AND s.tenant_id=d.tenant_id
 RETURNING d.id,d.app_model_config_id
), model AS (
 UPDATE app_model_configs m SET opening_statement=c.opening_statement,
 suggested_questions=c.suggested_questions,suggested_questions_after_answer=c.suggested_questions_after_answer,
 model=c.model,user_input_form=c.user_input_form,dataset_query_variable=c.dataset_query_variable,
 pre_prompt=c.pre_prompt,agent_mode=c.agent_mode,sensitive_word_avoidance=c.sensitive_word_avoidance,
 retriever_resource=c.retriever_resource,prompt_type=c.prompt_type,chat_prompt_config=c.chat_prompt_config,
 completion_prompt_config=c.completion_prompt_config,dataset_configs=c.dataset_configs,
 file_upload=c.file_upload
 FROM app a,apps s JOIN app_model_configs c ON c.app_id=s.id AND c.id=s.app_model_config_id
 WHERE m.id=a.app_model_config_id AND m.app_id=a.id AND s.id=sqlc.arg(source_app)::text::uuid
 AND s.tenant_id=sqlc.arg(tenant)::text::uuid
)
UPDATE agent_config_snapshots v SET summary=s.summary,version_note=s.version_note
FROM agent_config_snapshots s,agents g
WHERE g.tenant_id=v.tenant_id AND v.agent_id=g.id AND g.app_id=sqlc.arg(target_app)::text::uuid AND s.tenant_id=sqlc.arg(tenant)::text::uuid AND v.tenant_id=s.tenant_id
 AND s.id=sqlc.arg(original)::text::uuid AND v.id=g.active_config_snapshot_id;
