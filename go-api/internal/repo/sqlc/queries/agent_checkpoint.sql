-- name: LockChildCheckpoint :one
SELECT c.app_id::text AS app,b.id::text AS participant,
 (b.status='active' AND w.status='active' AND w.active_guard=1)::boolean AS active,
 (b.status='retired' AND w.status='retired' AND EXISTS(
   SELECT 1 FROM agent_call_parent_runs p WHERE p.tenant_id=b.tenant_id
   AND p.root_run_id=sqlc.arg(root)::text::uuid AND p.workflow_run_id=p.root_run_id
   AND p.surface='workflow' AND p.parent_call_id IS NULL AND p.closed_at IS NOT NULL))::boolean AS retired
FROM conversations c JOIN agent_workspace_bindings b ON c.app_id=b.app_id AND c.agent_workspace_binding_id=b.id
 JOIN agent_workspaces w ON w.tenant_id=b.tenant_id AND w.id=b.workspace_id AND w.app_id=c.app_id
 AND w.owner_type='conversation' AND w.owner_id=c.id AND w.owner_scope_key='root'
WHERE c.id=sqlc.arg(context_id)::text::uuid AND c.mode='agent' AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid
 AND b.agent_config_version_kind='snapshot' AND b.agent_config_version_id=sqlc.arg(pin)::text::uuid
FOR UPDATE OF c,w,b;

-- name: ChildAgentReceipt :one
SELECT coalesce(m.message_metadata,'')::text AS metadata FROM messages m
WHERE m.app_id=sqlc.arg(app)::text::uuid AND m.id=sqlc.arg(call_id)::text::uuid
 AND m.conversation_id=sqlc.arg(context_id)::text::uuid AND m.app_mode='agent' AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
FOR UPDATE;

-- name: SaveChildBinding :execrows
UPDATE agent_workspace_bindings SET session_snapshot=sqlc.arg(snapshot)::text,updated_at=timezone('UTC',clock_timestamp())
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND id=sqlc.arg(participant)::text::uuid AND status='active';

-- name: SaveChildMessage :execrows
INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,answer,message_unit_price,answer_unit_price,total_price,currency,
 from_source,from_account_id,from_end_user_id,agent_based,app_mode,status,error,message_metadata)
SELECT sqlc.arg(call_id)::text::uuid,c.app_id,c.id,'{}',sqlc.arg(task)::text,'[]',sqlc.arg(answer)::text,0,0,0,'USD',
 c.from_source,c.from_account_id,c.from_end_user_id,true,'agent',sqlc.arg(status)::text,nullif(sqlc.arg(failure)::text,''),sqlc.arg(metadata)::text
FROM conversations c WHERE c.id=sqlc.arg(context_id)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid ON CONFLICT (id) DO NOTHING;

-- name: SaveChildUsage :exec
INSERT INTO agent_call_execution_usage(tenant_id,execution_id,call_id,prompt_tokens,completion_tokens,total_tokens,cost,currency)
SELECT c.tenant_id,sqlc.arg(execution)::text::uuid,c.id,sqlc.arg(prompt)::bigint,sqlc.arg(completion)::bigint,sqlc.arg(total_tokens)::bigint,
 nullif(sqlc.arg(cost)::text,'')::numeric,nullif(sqlc.arg(currency)::text,'')
FROM agent_calls c WHERE c.id=sqlc.arg(call_id)::text::uuid AND c.tenant_id=sqlc.arg(tenant)::text::uuid
 AND c.parent_run_id=sqlc.arg(launch)::text::uuid AND c.dispatch_token=sqlc.arg(token)::text::uuid
 AND c.execution_ref=sqlc.arg(native)::text AND c.target_kind IN ('dify','temporary')
ON CONFLICT(tenant_id,execution_id) DO NOTHING;
