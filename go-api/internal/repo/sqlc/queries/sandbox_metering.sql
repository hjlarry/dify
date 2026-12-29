-- Serialize deliveries across API processes by locking the project's
-- immutable activation row. A rejected first batch rolls that row back too.
-- name: ActivateSandboxMetering :exec
INSERT INTO agent_sandbox_usage_events
 (id,provider,provider_project_id,source,source_event_id,event_type,occurred_at,received_at,correlation,payload,canonical_hash,payload_versions,resolution,projection_status)
VALUES (sqlc.arg(id)::text::uuid,'e2b',sqlc.arg(project)::text,'application','metering_activated','metering_activated',
 sqlc.arg(start_at)::timestamp,now(),'{}',sqlc.arg(payload)::json,sqlc.arg(digest)::text,'[]','{}','applied')
ON CONFLICT (provider,provider_project_id,source,source_event_id) DO NOTHING;

-- name: LockSandboxUsageEvent :one
SELECT e.id::text AS id,e.event_type,e.occurred_at,e.processed_at,
 coalesce(e.sandbox_id,'')::text AS sandbox_id,coalesce(e.provider_execution_id,'')::text AS execution_id,
 coalesce(e.purpose,'')::text AS purpose,e.payload,e.canonical_hash,e.payload_versions,e.resolution,
 e.projection_status,coalesce(e.projection_error_code,'')::text AS reason
FROM agent_sandbox_usage_events e
WHERE e.provider='e2b' AND e.provider_project_id=sqlc.arg(project)::text
 AND e.source=sqlc.arg(source)::text AND e.source_event_id=sqlc.arg(event_id)::text FOR UPDATE;

-- name: SaveSandboxUsageEvent :execrows
INSERT INTO agent_sandbox_usage_events AS e
 (id,provider,provider_project_id,source,source_event_id,event_type,sandbox_id,provider_execution_id,
  purpose,occurred_at,received_at,correlation,payload,canonical_hash,payload_versions,resolution,
  projection_status,projection_error_code,processed_at)
VALUES (sqlc.arg(id)::text::uuid,'e2b',sqlc.arg(project)::text,sqlc.arg(source)::text,sqlc.arg(event_id)::text,
 sqlc.arg(event_type)::text,nullif(sqlc.arg(sandbox)::text,''),nullif(sqlc.arg(execution)::text,''),
 nullif(sqlc.arg(purpose)::text,''),sqlc.arg(occurred_at)::timestamp,now(),'{}',sqlc.arg(payload)::json,sqlc.arg(digest)::text,
 sqlc.arg(versions)::json,sqlc.arg(resolution)::json,sqlc.arg(status)::text,nullif(sqlc.arg(reason)::text,''),sqlc.arg(processed_at)::timestamp)
ON CONFLICT(provider,provider_project_id,source,source_event_id) DO UPDATE SET
 sandbox_id=excluded.sandbox_id,provider_execution_id=excluded.provider_execution_id,
 canonical_hash=excluded.canonical_hash,payload_versions=excluded.payload_versions,resolution=excluded.resolution,
 projection_status=excluded.projection_status,projection_error_code=excluded.projection_error_code,
 processed_at=excluded.processed_at,updated_at=now()
WHERE e.id=excluded.id;

-- name: ExcludeSandboxEvents :exec
UPDATE agent_sandbox_usage_events SET projection_status='applied',projection_error_code='execution_predates_activation',updated_at=now()
WHERE provider='e2b' AND provider_project_id=sqlc.arg(project)::text AND source='provider'
 AND provider_execution_id IS NOT DISTINCT FROM nullif(sqlc.arg(execution)::text,'');

-- name: ExcludedSandboxExecution :one
SELECT EXISTS(SELECT 1 FROM agent_sandbox_usage_events e WHERE e.provider='e2b' AND e.provider_project_id=sqlc.arg(project)::text
 AND e.source='provider' AND e.provider_execution_id=sqlc.arg(execution)::text AND e.projection_error_code='execution_predates_activation') AS excluded;

-- name: DropPreActivationExecution :execrows
DELETE FROM agent_sandbox_executions WHERE provider='e2b' AND provider_project_id=sqlc.arg(project)::text
 AND id=sqlc.arg(id)::text::uuid AND started_at IS NULL;

-- name: VerifiedSandboxOwner :one
SELECT b.tenant_id::text AS tenant,b.app_id::text AS app,b.agent_id::text AS agent,b.workspace_id::text AS workspace,b.id::text AS binding,
 EXISTS (SELECT 1 FROM agent_sandbox_executions x WHERE x.provider='e2b' AND x.provider_project_id=sqlc.arg(project)::text
   AND x.sandbox_id=sqlc.arg(sandbox)::text AND x.attribution_status='resolved' AND x.binding_id<>b.id) AS other_owner
FROM agent_workspace_bindings b
JOIN agent_workspaces w ON w.tenant_id=b.tenant_id AND w.app_id=b.app_id AND w.id=b.workspace_id
JOIN apps a ON a.tenant_id=b.tenant_id AND a.id=b.app_id
JOIN agents g ON g.tenant_id=b.tenant_id AND g.id=b.agent_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.id=sqlc.arg(binding)::text::uuid
 AND b.backend_binding_ref=sqlc.arg(sandbox)::text AND w.backend_workspace_ref=sqlc.arg(sandbox)::text;

-- name: LockSandboxExecution :one
SELECT x.id::text AS id,x.sandbox_id,
 coalesce(x.tenant_id::text,'')::text AS tenant,coalesce(x.app_id::text,'')::text AS app,
 coalesce(x.agent_id::text,'')::text AS agent,coalesce(x.binding_id::text,'')::text AS binding,
 coalesce(x.workspace_id::text,'')::text AS workspace,x.attribution_status,x.template_id,x.template_build_id,
 x.vcpu_count,x.memory_mib,x.started_at,coalesce(x.started_at_source,'')::text AS start_source,
 coalesce(x.started_at_precision_ms,0)::integer AS precision_ms,x.terminal_event_at,x.metered_duration_ms,
 x.measurement_source,x.state,x.quality,coalesce(x.close_reason,'')::text AS close_reason,
 coalesce(x.terminal_event_id::text,'')::text AS terminal_event,x.last_reconciled_at,x.revision
FROM agent_sandbox_executions x
WHERE x.provider='e2b' AND x.provider_project_id=sqlc.arg(project)::text AND x.provider_execution_id=sqlc.arg(execution)::text FOR UPDATE;

-- name: SaveSandboxExecution :execrows
INSERT INTO agent_sandbox_executions AS x
 (id,provider,provider_project_id,sandbox_id,provider_execution_id,tenant_id,app_id,agent_id,binding_id,workspace_id,
 attribution_status,template_id,template_build_id,vcpu_count,memory_mib,started_at,started_at_source,started_at_precision_ms,
 terminal_event_at,metered_duration_ms,measurement_source,state,quality,close_reason,terminal_event_id,last_reconciled_at,revision)
VALUES (sqlc.arg(id)::text::uuid,'e2b',sqlc.arg(project)::text,sqlc.arg(sandbox)::text,sqlc.arg(execution)::text,
 nullif(sqlc.arg(tenant)::text,'')::uuid,nullif(sqlc.arg(app)::text,'')::uuid,nullif(sqlc.arg(agent)::text,'')::uuid,
 nullif(sqlc.arg(binding)::text,'')::uuid,nullif(sqlc.arg(workspace)::text,'')::uuid,
 sqlc.arg(attribution)::text,sqlc.narg(template_id)::text,sqlc.narg(template_build_id)::text,sqlc.narg(cpu)::bigint,
 sqlc.narg(memory_mib)::bigint,sqlc.arg(started_at)::timestamp,nullif(sqlc.arg(start_source)::text,''),nullif(sqlc.arg(precision_ms)::integer,0),
 sqlc.arg(terminal_event_at)::timestamp,sqlc.narg(duration_ms)::bigint,sqlc.arg(measurement_source)::text,
 sqlc.arg(state)::text,sqlc.arg(quality)::text,nullif(sqlc.arg(close_reason)::text,''),nullif(sqlc.arg(terminal_event)::text,'')::uuid,
 sqlc.arg(reconciled_at)::timestamp,sqlc.arg(revision)::integer)
ON CONFLICT(provider,provider_project_id,provider_execution_id) DO UPDATE SET
 tenant_id=excluded.tenant_id,app_id=excluded.app_id,agent_id=excluded.agent_id,binding_id=excluded.binding_id,workspace_id=excluded.workspace_id,
 attribution_status=excluded.attribution_status,template_id=excluded.template_id,template_build_id=excluded.template_build_id,
 vcpu_count=excluded.vcpu_count,memory_mib=excluded.memory_mib,started_at=excluded.started_at,
 started_at_source=excluded.started_at_source,started_at_precision_ms=excluded.started_at_precision_ms,
 terminal_event_at=excluded.terminal_event_at,metered_duration_ms=excluded.metered_duration_ms,
 measurement_source=excluded.measurement_source,state=excluded.state,quality=excluded.quality,close_reason=excluded.close_reason,
 terminal_event_id=excluded.terminal_event_id,last_reconciled_at=excluded.last_reconciled_at,revision=excluded.revision,updated_at=now()
WHERE x.id=excluded.id;

-- name: SandboxMeteringState :one
SELECT (max(e.occurred_at) FILTER(WHERE e.source='application' AND e.event_type='collector_checkpoint'
        AND e.projection_status='applied'))::timestamp AS checkpoint_at,
 (max(e.occurred_at) FILTER(WHERE e.source='application' AND e.event_type='collector_checkpoint'
        AND e.projection_status='applied' AND e.purpose='full'))::timestamp AS full_scan_at,
 (count(*) FILTER(WHERE e.projection_status IN ('pending','unresolved')))::bigint AS unresolved_events,
 (count(*) FILTER(WHERE e.projection_status='conflict'))::bigint AS conflict_events,
 (SELECT count(*) FROM agent_sandbox_executions x WHERE x.provider_project_id=sqlc.arg(project)::text AND x.state='open')::bigint AS open_executions,
 (SELECT count(*) FROM agent_sandbox_executions x WHERE x.provider_project_id=sqlc.arg(project)::text AND x.attribution_status<>'resolved')::bigint AS unattributed_executions
FROM agent_sandbox_usage_events e WHERE e.provider_project_id=sqlc.arg(project)::text AND e.provider='e2b'
 AND (e.source='provider' OR e.event_type IN ('collector_checkpoint','collector_retention_gap'));
