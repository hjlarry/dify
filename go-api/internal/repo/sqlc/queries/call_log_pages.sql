-- name: ConsistentLogSource :one
SELECT (count(*)=1)::boolean AS consistent FROM (
 SELECT DISTINCT p.parent_agent_id,p.principal_kind,p.principal_id,p.surface,p.conversation_id,
                 p.workflow_run_id,p.parent_node_execution_id,p.parent_call_id
 FROM agent_call_parent_runs p
 WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
   AND p.root_run_id=sqlc.arg(root)::text::uuid AND p.id=ANY(sqlc.arg(parents)::text[]::uuid[])
) sources;

-- name: PageCallLogs :many
SELECT k.id::text AS call_id,k.parent_run_id::text AS parent,k.target_id::text AS target,k.target_kind,
 k.context_id,k.previous_call_id,k.created_at,k.status,k.terminal_reason,k.last_execution_state,k.wait_ended_reason,
 k.stop_requested_reason,k.stop_confirmed_source,k.deadline_at,k.wait_ended_at,k.stop_requested_at,k.cancel_dispatched_at,
 k.stop_confirmed_at,k.terminal_at,k.task_name,
 (nullif(k.log_output,'null'::jsonb) IS NOT NULL OR nullif(k.output_data,'null'::jsonb) IS NOT NULL)::boolean AS received,
 coalesce((SELECT max(m.sequence) FROM agent_call_messages m
  WHERE m.tenant_id=k.tenant_id AND m.call_id=k.id),0)::int AS last_sequence,
 (CASE WHEN sqlc.arg(root)::text<>'' AND k.target_kind='temporary' AND coalesce(k.task_name,'')='' THEN
   CASE WHEN k.previous_call_id IS NULL THEN k.log_input ELSE
   (SELECT initial.log_input FROM agent_calls initial
    JOIN agent_call_contexts x ON x.id=initial.context_id AND x.tenant_id=initial.tenant_id
     AND x.target_id=initial.target_id AND x.target_kind=initial.target_kind AND x.snapshot_id=initial.snapshot_id
    JOIN agent_call_parent_runs first_parent ON first_parent.id=initial.parent_run_id AND first_parent.tenant_id=initial.tenant_id
     AND first_parent.root_run_id=initial.root_run_id
    WHERE initial.tenant_id=k.tenant_id AND initial.target_id=k.target_id AND initial.target_kind=k.target_kind
     AND initial.context_id=k.context_id AND initial.context_generation=1 AND initial.previous_call_id IS NULL
     AND initial.task_name IS NULL AND initial.parent_run_id::text=k.snapshot_id
     AND (x.app_id,x.parent_agent_id,x.principal_kind,x.principal_id,x.surface,x.conversation_id,x.workflow_run_id,x.parent_node_execution_id)
       IS NOT DISTINCT FROM (p.app_id,p.parent_agent_id,p.principal_kind,p.principal_id,p.surface,p.conversation_id,p.workflow_run_id,p.parent_node_execution_id)
     AND (first_parent.app_id,first_parent.parent_agent_id,first_parent.principal_kind,first_parent.principal_id,first_parent.surface,
          first_parent.conversation_id,first_parent.workflow_run_id,first_parent.parent_node_execution_id)
       IS NOT DISTINCT FROM (p.app_id,p.parent_agent_id,p.principal_kind,p.principal_id,p.surface,p.conversation_id,p.workflow_run_id,p.parent_node_execution_id)
    LIMIT 1) END
 END)::jsonb AS original_input
FROM agent_calls k JOIN agent_call_parent_runs p ON p.tenant_id=k.tenant_id AND p.root_run_id=k.root_run_id AND p.id=k.parent_run_id
WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid
 AND k.root_run_id=coalesce(nullif(sqlc.arg(root)::text,'')::uuid,k.parent_run_id)
 AND k.parent_run_id=ANY(sqlc.arg(parents)::text[]::uuid[]) AND k.target_kind IN ('dify','temporary','external')
 AND (sqlc.arg(selected)::text='' OR k.id=nullif(sqlc.arg(selected)::text,'')::uuid)
 AND (NOT sqlc.arg(historical)::boolean OR k.status NOT IN ('queued','dispatching','running'))
 AND (sqlc.arg(after_id)::text='' OR (k.created_at,k.id)>
     (SELECT a.created_at,a.id FROM agent_calls a WHERE a.id=nullif(sqlc.arg(after_id)::text,'')::uuid AND a.tenant_id=k.tenant_id))
ORDER BY k.created_at,k.id LIMIT sqlc.arg(fetch_count)::int;

-- name: LogCallContents :one
SELECT k.log_input,k.log_output,k.input_data,k.output_data,k.output_file_slots,k.terminal_message_sequence,k.execution_ref,
 (CASE WHEN k.target_kind='external' THEN (SELECT coalesce(nullif(m.log_payload,'null'::jsonb),m.payload)
  FROM agent_call_messages m WHERE m.tenant_id=k.tenant_id AND m.call_id=k.id
  AND m.kind='needs_input' AND m.payload->>'kind'='authorization_required'
  ORDER BY m.sequence DESC LIMIT 1) END)::jsonb AS authorization_action
FROM agent_calls k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.id=sqlc.arg(call_id)::text::uuid
 AND k.parent_run_id=sqlc.arg(parent)::text::uuid AND k.root_run_id=sqlc.arg(root)::text::uuid;

-- name: LogTargetDisplay :many
SELECT g.id::text AS agent,g.name,g.icon_type,g.icon,g.icon_background FROM agents g
JOIN agent_config_snapshots s ON s.tenant_id=g.tenant_id AND s.agent_id=g.id AND s.id=g.active_config_snapshot_id
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=ANY(sqlc.arg(agents)::text[]::uuid[])
 AND g.agent_kind='dify_agent' AND g.scope='roster' AND g.status='active' AND g.archived_at IS NULL
 AND g.active_config_has_model
 AND (NOT (g.source='agent_app' OR (g.source='imported' AND g.app_id IS NOT NULL)) OR EXISTS(
   SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id AND r.current_snapshot_id=s.id
   AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')));

-- name: NativeLogUsage :one
SELECT u.prompt_tokens,u.completion_tokens,u.total_tokens,coalesce(u.cost::text,'')::text AS cost,u.currency
FROM agent_call_execution_usage u WHERE u.tenant_id=sqlc.arg(tenant)::text::uuid
 AND u.call_id=sqlc.arg(call_id)::text::uuid AND u.execution_id=sqlc.arg(execution)::text::uuid;

-- name: CallBranchUsage :many
SELECT k.id::text AS call_id,k.target_kind,k.target_id::text AS target,k.status,k.execution_ref,
 (u.call_id IS NOT NULL)::boolean AS reported,coalesce(u.total_tokens,0)::bigint AS total,
 coalesce(u.cost::text,'')::text AS cost,coalesce(u.currency,'')::text AS currency,
 (k.target_kind='dify' AND EXISTS(SELECT 1 FROM agent_call_parent_runs child
   WHERE child.tenant_id=k.tenant_id AND child.id=k.id AND child.parent_call_id=k.id
     AND child.root_run_id=k.root_run_id AND child.parent_agent_id=k.target_id))::boolean AS nested
FROM agent_calls k LEFT JOIN agent_call_execution_usage u ON u.tenant_id=k.tenant_id AND u.call_id=k.id
 AND u.execution_id=CASE WHEN replace(k.execution_ref,'-','') ~ '^[A-Fa-f0-9]{32}$'
     THEN replace(k.execution_ref,'-','')::uuid END
WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.root_run_id=sqlc.arg(root)::text::uuid
 AND k.parent_run_id=ANY(sqlc.arg(parents)::text[]::uuid[]) AND k.target_kind IN ('dify','temporary','external')
 AND (sqlc.arg(after_id)::text='' OR k.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
ORDER BY k.id LIMIT 100;

-- name: HistoryMessageRoots :many
SELECT p.id::text AS parent FROM agent_call_parent_runs p
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.conversation_id=sqlc.arg(conversation)::text::uuid
 AND p.principal_kind=sqlc.arg(kind)::text AND p.principal_id=sqlc.arg(actor)::text::uuid
 AND p.surface='agent_app' AND p.parent_call_id IS NULL AND p.root_run_id=p.id
 AND p.id=ANY(sqlc.arg(roots)::text[]::uuid[]);

-- name: HistoryCallContents :many
SELECT k.id::text AS id,k.log_input,k.log_output,k.input_data,k.output_data,k.terminal_message_sequence
FROM agent_calls k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.root_run_id=k.parent_run_id
 AND k.id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: HistoryCallMessages :many
WITH ranked AS (
 SELECT e.id,row_number() OVER (PARTITION BY e.call_id ORDER BY e.sequence) AS position,
   (k.status='failed' AND e.sequence<=k.terminal_message_sequence
     AND e.kind='progress' AND e.message_key LIKE 'native-progress:%') AS partial
 FROM agent_call_messages e JOIN agent_calls k ON k.id=e.call_id AND k.tenant_id=e.tenant_id
 WHERE e.tenant_id=sqlc.arg(tenant)::text::uuid AND e.call_id=ANY(sqlc.arg(ids)::text[]::uuid[])
)
SELECT m.* FROM agent_call_messages m JOIN ranked r ON r.id=m.id
WHERE r.position<=101 OR r.partial
ORDER BY m.call_id,m.sequence;
