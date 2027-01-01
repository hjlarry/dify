-- name: CutoverWork :one
-- Cross-tenant totals only, for the offline worker handoff. Only retained
-- run types participate. Match the complete owner, not just the run UUID.
WITH active_runs AS (
 SELECT id,tenant_id,app_id,workflow_id,task_id,status
 FROM workflow_runs WHERE type IN ('workflow','chat') AND status IN ('scheduled','running','paused')
), active_jobs AS (
 SELECT run_id,tenant_id,app_id,task_id,state,pause_id,admitted_at,effect_pending
 FROM go_workflow_jobs WHERE state<>'finished'
), ownership AS (
 SELECT r.id,r.status,j.run_id,j.state,j.admitted_at,j.effect_pending,
  (r.status='paused' AND j.state='paused' AND EXISTS (
   SELECT FROM workflow_pauses p WHERE p.workflow_run_id=r.id AND p.id=j.pause_id
    AND p.workflow_id=r.workflow_id AND p.resumed_at IS NULL
  )) AS paused
 FROM active_runs r FULL JOIN active_jobs j ON j.run_id=r.id AND j.tenant_id=r.tenant_id
  AND j.app_id=r.app_id AND j.task_id=r.task_id
)
SELECT
 count(*) FILTER(WHERE run_id IS NULL AND status='scheduled') AS legacy_scheduled,
 count(*) FILTER(WHERE run_id IS NULL AND status='running') AS legacy_running,
 count(*) FILTER(WHERE run_id IS NULL AND status='paused') AS legacy_paused,
 count(*) FILTER(WHERE state='ready') AS go_ready,
 count(*) FILTER(WHERE state='running') AS go_running,
 count(*) FILTER(WHERE paused) AS go_paused,
 count(*) FILTER(WHERE run_id IS NOT NULL AND (id IS NULL OR admitted_at IS NULL
   OR ((state='paused' OR status='paused') AND NOT paused))) AS invalid_jobs,
 count(*) FILTER(WHERE effect_pending) AS uncertain_effects,
 (SELECT count(*) FROM workflow_pauses p LEFT JOIN workflow_runs r ON r.id=p.workflow_run_id
  WHERE p.resumed_at IS NULL AND (r.id IS NULL OR
   (r.type IN ('workflow','chat') AND (r.workflow_id<>p.workflow_id OR r.status<>'paused')))) AS detached_pauses,
 (SELECT count(*) FROM workflow_trigger_logs l
  WHERE l.status IN ('pending','queued','running','paused','retrying')
   AND NOT EXISTS(SELECT FROM active_jobs j JOIN active_runs r ON r.id=j.run_id
     WHERE j.run_id=l.workflow_run_id AND j.tenant_id=l.tenant_id AND j.app_id=l.app_id
      AND l.workflow_id=r.workflow_id)) AS unowned_triggers,
 (SELECT count(*) FROM agent_calls WHERE target_kind IN ('dify','temporary','external') AND terminal_at IS NULL) AS active_calls,
 (SELECT count(*) FROM documents d JOIN datasets k ON k.id=d.dataset_id AND k.tenant_id=d.tenant_id
  WHERE k.provider='vendor' AND coalesce(k.runtime_mode,'general')='general'
   AND d.enabled AND NOT d.archived AND NOT coalesce(d.is_paused,false)
   AND d.indexing_status IN ('waiting','parsing','cleaning','splitting','indexing')
   AND NOT EXISTS(SELECT FROM go_knowledge_jobs j WHERE j.tenant_id=d.tenant_id AND j.dataset_id=d.dataset_id
    AND j.document_id=d.id AND j.kind IN ('ingest','refresh') AND j.completed_at IS NULL)) AS unowned_documents,
 (SELECT count(*) FROM go_knowledge_jobs WHERE completed_at IS NULL) AS knowledge_jobs,
 (SELECT count(*) FROM go_trigger_deliveries) AS trigger_deliveries,
 (SELECT count(*) FROM go_trigger_refunds) AS trigger_refunds,
 (SELECT count(*) FROM go_workflow_form_mail WHERE failed_at IS NULL) AS form_mail,
 (SELECT count(*) FROM go_message_tasks WHERE expires_at>now()) AS live_message_tasks
FROM ownership;
