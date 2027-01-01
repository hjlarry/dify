-- name: AgentCallMaterials :many
-- A transfer cannot select a blob key. A ToolFile requires the producer's
-- native run or an accepted delivery in this exact parent, even within a tenant.
SELECT u.id::text AS id,u.name::text AS name,u.size::bigint AS size,u.extension::text AS extension,
    coalesce(u.mime_type,'')::text AS media,'local_file'::text AS method,u.key::text AS object_key
FROM upload_files u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid
 AND u.id=ANY(sqlc.arg(uploads)::text[]::uuid[])
UNION ALL
SELECT t.id::text,t.name::text,t.size::bigint,''::text,t.mimetype::text,'tool_file'::text,t.file_key::text
FROM tool_files t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid
 AND t.id=ANY(sqlc.arg(tools)::text[]::uuid[])
 AND (t.agent_run_id=nullif(sqlc.arg(native)::text,'')::uuid OR EXISTS(
   SELECT 1 FROM agent_call_files f JOIN agent_calls c ON c.id=f.call_id AND c.tenant_id=f.tenant_id
    WHERE f.tenant_id=t.tenant_id AND f.file_id=t.id
    AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid));

-- name: OriginalCallPlan :one
-- App continuations may use another turn of the same conversation. A
-- workflow continuation must belong to the same run and node execution.
SELECT prior.* FROM agent_call_parent_runs prior
JOIN agent_call_parent_runs p ON p.id=sqlc.arg(launch)::text::uuid
 AND p.tenant_id=prior.tenant_id AND p.app_id=prior.app_id AND p.parent_agent_id=prior.parent_agent_id
 AND p.principal_kind=prior.principal_kind AND p.principal_id=prior.principal_id AND p.surface=prior.surface
 AND p.conversation_id IS NOT DISTINCT FROM prior.conversation_id
 AND p.workflow_run_id IS NOT DISTINCT FROM prior.workflow_run_id
 AND p.parent_node_execution_id IS NOT DISTINCT FROM prior.parent_node_execution_id
WHERE prior.id=sqlc.arg(pin)::text::uuid AND p.tenant_id=sqlc.arg(tenant)::text::uuid
 AND p.root_run_id=sqlc.arg(root)::text::uuid AND p.principal_id=sqlc.arg(actor)::text::uuid
 AND p.principal_kind=sqlc.arg(actor_role)::text AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.parent_agent_id=sqlc.arg(agent)::text::uuid
 AND (prior.parent_call_id IS NULL OR EXISTS(
     SELECT 1 FROM agent_calls c JOIN agent_call_parent_runs a ON a.id=c.parent_run_id AND a.tenant_id=c.tenant_id
     WHERE c.id=prior.parent_call_id AND c.target_kind='dify' AND c.target_id=prior.parent_agent_id
      AND c.tenant_id=prior.tenant_id AND c.root_run_id=prior.root_run_id
      AND c.context_id=prior.conversation_id AND c.snapshot_id=prior.config->>'configuration_id'
      AND a.principal_id=prior.principal_id AND a.principal_kind=prior.principal_kind));

-- name: CallProducerKey :one
SELECT file_key::text FROM tool_files
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(file_id)::text::uuid AND agent_run_id=sqlc.arg(native)::text::uuid;

-- name: PublishCallFile :one
INSERT INTO agent_call_files(id,tenant_id,call_id,file_id,name,mime_type,size,source_url,created_at)
SELECT gen_random_uuid(),t.tenant_id,sqlc.arg(call_id)::text::uuid,t.id,t.name,t.mimetype,t.size,t.original_url,timezone('UTC',clock_timestamp())
FROM tool_files t WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.id=sqlc.arg(file_id)::text::uuid
 AND t.agent_run_id=sqlc.arg(native)::text::uuid AND t.file_key=sqlc.arg(object_key)
ON CONFLICT(tenant_id,call_id,file_id) DO UPDATE SET file_id=excluded.file_id
RETURNING *;

-- name: StoreCallSlots :execrows
UPDATE agent_calls SET output_file_slots=sqlc.arg(slots)::jsonb
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(call_id)::text::uuid;

-- name: DeliveredCallFiles :many
SELECT f.* FROM agent_call_files f JOIN agent_calls c ON c.tenant_id=f.tenant_id AND c.id=f.call_id
WHERE c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.root_run_id=sqlc.arg(root)::text::uuid
 AND c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY f.created_at,f.id;

-- name: CreateCallToolFile :execrows
INSERT INTO tool_files(id,user_id,tenant_id,conversation_id,file_key,mimetype,name,size,agent_run_id,original_url)
VALUES(sqlc.arg(file_id)::text::uuid,sqlc.arg(actor)::text::uuid,sqlc.arg(tenant)::text::uuid,
 nullif(sqlc.arg(conversation)::text,'')::uuid,sqlc.arg(object_key),sqlc.arg(media),sqlc.arg(name),sqlc.arg(size),sqlc.arg(native)::text::uuid,nullif(sqlc.arg(source_url)::text,''))
ON CONFLICT (id) DO NOTHING;

-- name: CallSupplementMaterials :many
SELECT m.material_ids FROM agent_call_messages m
WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.call_id=sqlc.arg(call_id)::text::uuid
 AND m.kind='supplement' AND m.material_ids IS NOT NULL;

-- name: NestedCallDelivery :one
SELECT EXISTS(SELECT 1 FROM agent_call_parent_runs p
 JOIN agent_calls c ON c.parent_run_id=p.id AND c.tenant_id=p.tenant_id AND c.root_run_id=p.root_run_id
 JOIN agent_call_files f ON f.tenant_id=c.tenant_id AND f.call_id=c.id
 WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.root_run_id=sqlc.arg(root)::text::uuid
 AND p.parent_call_id=sqlc.arg(child)::text::uuid AND p.native_run_id=sqlc.arg(native)::text::uuid
 AND f.file_id=sqlc.arg(file_id)::text::uuid);

-- name: AgentReplyDeliveries :many
-- Only an acknowledged, successful direct child of the exact message may
-- publish a card. Re-read this chain for downloads as well as history.
SELECT p.id::text AS launch,p.native_run_id::text AS native,m.id::text AS message_id,
 f.file_id::text AS file_id,f.name,f.mime_type,f.size,t.file_key
FROM agent_call_parent_runs p
JOIN messages m ON m.id=p.source_message_id AND m.app_id=p.app_id AND m.conversation_id=p.conversation_id
JOIN conversations v ON v.id=m.conversation_id AND v.app_id=p.app_id
JOIN agent_calls c ON c.parent_run_id=p.id AND c.root_run_id=p.id AND c.tenant_id=p.tenant_id
JOIN agent_call_files f ON f.call_id=c.id AND f.tenant_id=p.tenant_id
JOIN tool_files t ON t.id=f.file_id AND t.tenant_id=p.tenant_id AND t.user_id=p.principal_id
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.id=ANY(sqlc.arg(launches)::text[]::uuid[]) AND p.root_run_id=p.id AND p.parent_call_id IS NULL
 AND p.conversation_id=sqlc.arg(conversation)::text::uuid AND p.surface='agent_app' AND p.native_run_id IS NOT NULL
 AND p.principal_kind=sqlc.arg(actor_role)::text AND p.principal_id=sqlc.arg(actor)::text::uuid
 AND NOT v.is_deleted AND m.status='normal' AND m.error IS NULL
 AND ((p.principal_kind='account' AND m.from_account_id=p.principal_id AND v.from_account_id=p.principal_id
       AND m.from_end_user_id IS NULL AND v.from_end_user_id IS NULL)
   OR (p.principal_kind='end_user' AND m.from_end_user_id=p.principal_id AND v.from_end_user_id=p.principal_id
       AND m.from_account_id IS NULL AND v.from_account_id IS NULL))
 AND c.status='succeeded' AND c.delivery_consumed_at IS NOT NULL AND t.agent_run_id IS NOT NULL
 AND ((c.target_kind IN ('dify','temporary') AND replace(t.agent_run_id::text,'-','')=replace(c.execution_ref,'-',''))
 OR (c.target_kind='external' AND c.execution_ref=c.id::text AND t.agent_run_id=c.id))
ORDER BY f.created_at,f.id;
