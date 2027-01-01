-- name: MarkAgentCallStopping :execrows
UPDATE agent_calls SET stop_requested_at=coalesce(stop_requested_at,timezone('UTC',clock_timestamp())),
 stop_requested_reason=CASE WHEN stop_requested_at IS NULL THEN sqlc.arg(reason)::text ELSE stop_requested_reason END,
 wait_ended_at=CASE WHEN sqlc.arg(reason)::text='deadline_exceeded' THEN coalesce(wait_ended_at,timezone('UTC',clock_timestamp())) ELSE wait_ended_at END,
 wait_ended_reason=CASE WHEN sqlc.arg(reason)::text='deadline_exceeded' AND wait_ended_at IS NULL THEN sqlc.arg(reason)::text ELSE wait_ended_reason END
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND parent_run_id=sqlc.arg(launch)::text::uuid AND id=sqlc.arg(call_id)::text::uuid AND terminal_at IS NULL;

-- name: ActiveBranchCalls :many
SELECT c.id::text FROM agent_calls c WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
 AND c.root_run_id=sqlc.arg(root)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid
 AND c.target_kind IN ('dify','temporary','external') ORDER BY c.id;

-- name: CloseChildCallParents :many
UPDATE agent_call_parent_runs p SET closed_at=coalesce(closed_at,timezone('UTC',clock_timestamp()))
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.root_run_id=sqlc.arg(root)::text::uuid
 AND p.principal_kind=sqlc.arg(actor_role)::text AND p.principal_id=sqlc.arg(actor)::text::uuid
 AND p.parent_call_id=sqlc.arg(call_id)::text::uuid RETURNING p.*;

-- name: CloseCallParent :execrows
UPDATE agent_call_parent_runs p SET closed_at=coalesce(closed_at,timezone('UTC',clock_timestamp()))
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.root_run_id=sqlc.arg(root)::text::uuid
 AND p.id=sqlc.arg(launch)::text::uuid;

-- name: CloseWorkflowCallParents :many
UPDATE agent_call_parent_runs p SET closed_at=coalesce(closed_at,timezone('UTC',clock_timestamp()))
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.root_run_id=sqlc.arg(run_id)::text::uuid AND p.workflow_run_id=sqlc.arg(run_id)::text::uuid
 AND p.surface='workflow' AND p.parent_call_id IS NULL RETURNING p.*;

-- name: CloseTaskCallParents :many
UPDATE agent_call_parent_runs p SET closed_at=coalesce(closed_at,timezone('UTC',clock_timestamp()))
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.app_task_id=sqlc.arg(task)::text::uuid AND p.principal_kind=sqlc.arg(actor_role)::text
 AND p.principal_id=sqlc.arg(actor)::text::uuid AND p.surface='agent_app' AND p.root_run_id=p.id
 AND p.parent_call_id IS NULL RETURNING p.*;

-- name: LockCallConversation :exec
-- Serializes new launches with deletion without inverting the child
-- dispatch lock order (parent, call, context, then conversation).
SELECT pg_advisory_xact_lock(hashtextextended('agent-conversation:' || sqlc.arg(conversation)::text,0));

-- name: CloseConversationCallParents :many
UPDATE agent_call_parent_runs p SET closed_at=timezone('UTC',clock_timestamp())
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.conversation_id=sqlc.arg(conversation)::text::uuid AND p.principal_kind=sqlc.arg(actor_role)::text
 AND p.principal_id=sqlc.arg(actor)::text::uuid AND p.surface='agent_app' AND p.root_run_id=p.id
 AND p.parent_call_id IS NULL AND p.closed_at IS NULL RETURNING p.*;
