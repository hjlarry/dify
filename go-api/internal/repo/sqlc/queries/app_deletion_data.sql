-- Each batch removes children before losing the ID that proves ownership.
-- name: DeleteAppMessageBatch :execrows
WITH batch AS (
 SELECT id FROM messages WHERE app_id=sqlc.arg(app)::text::uuid LIMIT 500
), feedback AS (
 DELETE FROM message_feedbacks WHERE message_id IN (SELECT id FROM batch)
), chains AS (
 DELETE FROM message_chains WHERE message_id IN (SELECT id FROM batch)
), thoughts AS (
 DELETE FROM message_agent_thoughts WHERE message_id IN (SELECT id FROM batch)
), files AS (
 DELETE FROM message_files WHERE message_id IN (SELECT id FROM batch)
), retrieval AS (
 DELETE FROM dataset_retriever_resources WHERE message_id IN (SELECT id FROM batch)
), extra AS (
 DELETE FROM execution_extra_contents WHERE message_id IN (SELECT id FROM batch)
)
DELETE FROM messages WHERE id IN (SELECT id FROM batch);

-- name: DeleteAppConversationBatch :execrows
WITH batch AS (
 SELECT id FROM conversations WHERE app_id=sqlc.arg(app)::text::uuid LIMIT 500
), variables AS (
 DELETE FROM tool_conversation_variables WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND conversation_id IN (SELECT id FROM batch)
), app_variables AS (
 DELETE FROM workflow_conversation_variables WHERE app_id=sqlc.arg(app)::text::uuid AND conversation_id IN (SELECT id FROM batch)
)
DELETE FROM conversations WHERE id IN (SELECT id FROM batch);

-- Captured ownership takes precedence over the fallback to a workflow run.
-- name: DeleteAppExecutionBatch :execrows
DELETE FROM workflow_node_executions WHERE id IN (
 SELECT n.id FROM workflow_node_executions n WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND
 (n.app_id=sqlc.arg(app)::text::uuid OR (n.triggered_from='workflow-tool' AND
  coalesce(nullif(n.process_data,'')::jsonb->>'workflow_tool_root_app_id',
    (SELECT r.app_id::text FROM workflow_runs r WHERE r.tenant_id=n.tenant_id AND r.id=n.workflow_run_id))=sqlc.arg(app)::text))
 LIMIT 500);

-- name: DeleteAppRunBatch :execrows
WITH batch AS (
 SELECT id FROM workflow_runs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid LIMIT 500
), jobs AS (
 DELETE FROM go_workflow_jobs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND run_id IN (SELECT id FROM batch) AND state='finished'
), logs AS (
 DELETE FROM workflow_app_logs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND workflow_run_id IN (SELECT id FROM batch)
), extra AS (
 DELETE FROM execution_extra_contents WHERE workflow_run_id IN (SELECT id FROM batch)
)
DELETE FROM workflow_runs WHERE id IN (SELECT id FROM batch);

-- name: DeleteAppFormBatch :execrows
WITH batch AS (
 SELECT id FROM human_input_forms WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid LIMIT 500
), recipients AS (
 DELETE FROM human_input_form_recipients WHERE form_id IN (SELECT id FROM batch)
), deliveries AS (
 DELETE FROM human_input_form_deliveries WHERE form_id IN (SELECT id FROM batch)
), user_files AS (
 DELETE FROM human_input_form_upload_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND form_id IN (SELECT id FROM batch)
), tokens AS (
 DELETE FROM human_input_form_upload_tokens WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND form_id IN (SELECT id FROM batch)
), extra AS (
 DELETE FROM execution_extra_contents WHERE form_id IN (SELECT id FROM batch)
)
DELETE FROM human_input_forms WHERE id IN (SELECT id FROM batch);

-- name: DeleteAppTraceBatch :execrows
WITH batch AS (
 SELECT id FROM application_trace_runs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid LIMIT 500
), invocations AS (
 DELETE FROM application_trace_invocations WHERE run_id IN (SELECT id FROM batch)
), spans AS (
 DELETE FROM application_trace_batches WHERE run_id IN (SELECT id FROM batch)
)
DELETE FROM application_trace_runs WHERE id IN (SELECT id FROM batch);

-- name: DeleteAppTriggerLogBatch :execrows
DELETE FROM workflow_trigger_logs WHERE id IN (
 SELECT id FROM workflow_trigger_logs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid LIMIT 500);

-- Only selections are application-owned. Keep the credentials and consent.
-- name: DeleteAppSelectionBatch :one
WITH choices AS (
 DELETE FROM app_connections WHERE id IN (
  SELECT id FROM app_connections WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid LIMIT 500)
 RETURNING id
), sessions AS (
 DELETE FROM session_connections WHERE id IN (
  SELECT id FROM session_connections WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid LIMIT 500)
 RETURNING id
)
SELECT greatest((SELECT count(*) FROM choices),(SELECT count(*) FROM sessions))::bigint AS removed;

-- name: DeleteAppDefinitionBatch :execrows
DELETE FROM workflows WHERE id IN (
 SELECT id FROM workflows WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid LIMIT 500);

-- The remaining app metadata is small and can be removed in a single commit.
-- End users must survive this step to identify the candidates for file reclamation.
-- name: DeleteAppMetadata :exec
WITH cancel AS (
 DELETE FROM go_message_tasks WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
), jobs AS (
 DELETE FROM go_workflow_jobs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND state='finished'
), reports AS (
 DELETE FROM go_agent_investigations WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
), model AS (
 DELETE FROM app_model_configs WHERE app_id=sqlc.arg(app)::text::uuid
), trace AS (
 DELETE FROM trace_app_config WHERE app_id=sqlc.arg(app)::text::uuid
), versions AS (
 DELETE FROM workflow_version_counters WHERE app_id=sqlc.arg(app)::text::uuid
), history AS (
 DELETE FROM workflow_app_logs WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
), draft_variables AS (
 DELETE FROM workflow_draft_variables WHERE app_id=sqlc.arg(app)::text::uuid
), conversation_variables AS (
 DELETE FROM workflow_conversation_variables WHERE app_id=sqlc.arg(app)::text::uuid
), debug AS (
 DELETE FROM agent_debug_conversations WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
), providers AS (
 DELETE FROM tool_workflow_providers WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 RETURNING id
), workflow_labels AS (
 DELETE FROM tool_label_bindings b USING providers p WHERE b.tool_type='workflow' AND b.tool_id=p.id::text
), datasets AS (
 DELETE FROM app_dataset_joins WHERE app_id=sqlc.arg(app)::text::uuid
), spaces AS (
 DELETE FROM app_knowledge_fs_space_joins WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
)
DELETE FROM message_feedbacks WHERE app_id=sqlc.arg(app)::text::uuid;
