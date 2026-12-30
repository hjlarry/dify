-- Public progress excludes the captured permissions, source credentials
-- and model configuration. Active jobs take priority in discovery.
-- name: UpgradeProgress :many
WITH progress AS (
 SELECT *,row_number() OVER(PARTITION BY old_dataset_id ORDER BY
  (status IN ('queued','running')) DESC, created_at DESC,id DESC) AS position
 FROM knowledge_fs_upgrade_jobs
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid
  AND (sqlc.arg(job)::text='' OR id=NULLIF(sqlc.arg(job)::text,'')::uuid)
  AND (sqlc.arg(recoverable)::boolean AND status IN ('queued','running','failed')
    OR NOT sqlc.arg(recoverable)::boolean AND old_dataset_id=ANY(sqlc.arg(datasets)::text[]::uuid[]))
)
SELECT id::text AS id,old_dataset_id::text AS dataset,COALESCE(new_control_space_id::text,'')::text AS control,
 status,stage,snapshot_at,completed_at,total_documents,completed_documents,total_sources,completed_sources,
 last_error_code,last_error_message
FROM progress WHERE sqlc.arg(recoverable)::boolean OR position=1
ORDER BY created_at DESC,id DESC;

-- name: KnownUpgrade :one
SELECT id::text AS id,old_dataset_id::text AS dataset,resolved_configuration,
 (idempotency_key=sqlc.arg(op_key)::text)::boolean AS replay
FROM knowledge_fs_upgrade_jobs WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND (idempotency_key=sqlc.arg(op_key)::text OR (sqlc.arg(include_active)::boolean
  AND old_dataset_id=sqlc.arg(dataset)::text::uuid AND status IN ('queued','running')))
ORDER BY (idempotency_key=sqlc.arg(op_key)::text) DESC,created_at DESC,id DESC LIMIT 1;

-- name: UpgradeScope :one
SELECT a.id::text AS owner,
 ARRAY(SELECT p.account_id::text FROM dataset_permissions p JOIN accounts m ON m.id=p.account_id
   JOIN tenant_account_joins j ON j.tenant_id=p.tenant_id AND j.account_id=m.id
   WHERE p.tenant_id=o.tenant_id AND p.dataset_id=sqlc.arg(dataset)::text::uuid
    AND p.has_permission AND m.status<>'banned' ORDER BY p.account_id)::text[] AS members,
 ARRAY(SELECT b.tag_id::text FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id
   WHERE b.tenant_id=o.tenant_id AND b.target_id=sqlc.arg(dataset)::text::uuid AND t.type='knowledge'
   ORDER BY b.tag_id)::text[] AS tags,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('app_id',apps.id,'caller_kind',
    CASE WHEN apps.mode IN ('agent','agent-chat') THEN 'agent' ELSE 'workflow' END) ORDER BY apps.id)
   FROM app_dataset_joins j JOIN apps ON apps.id=j.app_id AND apps.tenant_id=o.tenant_id
   WHERE j.dataset_id=sqlc.arg(dataset)::text::uuid AND apps.mode IN ('agent','agent-chat','workflow','advanced-chat')),'[]')::jsonb AS bindings,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('name',f.name,'type',f.type) ORDER BY f.created_at,f.id)
   FROM dataset_metadatas f WHERE f.tenant_id=o.tenant_id AND f.dataset_id=sqlc.arg(dataset)::text::uuid),'[]')::jsonb AS fields
FROM accounts a JOIN tenant_account_joins o ON o.account_id=a.id
WHERE o.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(owner_id)::text::uuid AND a.status<>'banned'
FOR SHARE OF a,o;

-- name: UpgradeOriginals :many
SELECT id::text AS id,name,data_source_type,coalesce(data_source_info,'')::text AS info,doc_metadata,
 indexing_status,coalesce(is_paused,false)::boolean AS paused,enabled,archived
FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
ORDER BY position,id FOR SHARE;

-- name: CreateUpgrade :one
INSERT INTO knowledge_fs_upgrade_jobs(id,tenant_id,old_dataset_id,requested_by_account_id,owner_account_id,
 idempotency_key,snapshot_at,config_snapshot,permission_snapshot,app_binding_snapshot,tag_ids_snapshot,
 resolved_configuration,total_documents,total_sources)
VALUES(gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(dataset)::text::uuid,sqlc.arg(actor)::text::uuid,
 sqlc.arg(owner_id)::text::uuid,sqlc.arg(op_key)::text,now(),sqlc.arg(config)::json,sqlc.arg(permissions)::json,
 sqlc.arg(bindings)::json,sqlc.arg(tags)::json,sqlc.arg(resolved)::json,sqlc.arg(documents),sqlc.arg(sources))
RETURNING id::text;

-- name: SnapshotUpgradeDocuments :execrows
INSERT INTO knowledge_fs_upgrade_documents(id,job_id,tenant_id,old_document_id,name,data_source_type,
 data_source_info,metadata_snapshot,desired_enabled,legacy_archived,legacy_indexing_status,
 legacy_display_status,old_upload_file_id,source_key)
SELECT gen_random_uuid(),sqlc.arg(job)::text::uuid,sqlc.arg(tenant)::text::uuid,d.id,d.name,d.kind,
 d.info,d.metadata,d.enabled AND NOT d.archived,d.archived,d.indexing,NULLIF(d.display,''),NULLIF(d.upload,'')::uuid,NULLIF(d.source,'')
FROM json_to_recordset(sqlc.arg(docs)::json) AS d(id uuid,name text,kind text,info json,metadata json,
 enabled boolean,archived boolean,indexing text,display text,upload text,source text);

-- name: SnapshotUpgradeSources :execrows
INSERT INTO knowledge_fs_upgrade_sources(id,job_id,tenant_id,source_key,payload_snapshot)
SELECT gen_random_uuid(),sqlc.arg(job)::text::uuid,sqlc.arg(tenant)::text::uuid,s.key,s.payload
FROM json_to_recordset(sqlc.arg(sources)::json) AS s(key text,payload json);

-- name: LeaseUpgradeFiles :exec
INSERT INTO knowledge_fs_upgrade_file_leases(id,job_id,old_upload_file_id,expires_at)
SELECT gen_random_uuid(),d.job_id,d.old_upload_file_id,now()+interval '7 days' FROM knowledge_fs_upgrade_documents d
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.job_id=sqlc.arg(job)::text::uuid AND d.old_upload_file_id IS NOT NULL
GROUP BY d.job_id,d.old_upload_file_id ORDER BY d.old_upload_file_id;

-- name: LockRetryUpgrade :one
SELECT j.status, (j.status IN ('queued','running') AND j.updated_at > now()-interval '660 seconds')::boolean AS active,
 EXISTS(SELECT 1 FROM knowledge_fs_upgrade_jobs a WHERE a.tenant_id=j.tenant_id
  AND a.old_dataset_id=j.old_dataset_id AND a.id<>j.id AND a.status IN ('queued','running'))::boolean AS busy
FROM knowledge_fs_upgrade_jobs j WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid
 AND j.old_dataset_id=sqlc.arg(dataset)::text::uuid AND j.id=sqlc.arg(job)::text::uuid FOR UPDATE;

-- name: RequeueUpgrade :exec
WITH docs AS (
 UPDATE knowledge_fs_upgrade_documents SET status='pending',last_error_code=NULL,last_error_message=NULL,updated_at=now()
 WHERE job_id=sqlc.arg(job)::text::uuid AND status='failed'
), sources AS (
 UPDATE knowledge_fs_upgrade_sources SET status='pending',last_error_code=NULL,last_error_message=NULL,updated_at=now()
 WHERE job_id=sqlc.arg(job)::text::uuid AND status='failed'
)
UPDATE knowledge_fs_upgrade_jobs SET status='queued',last_error_code=NULL,last_error_message=NULL,
 completed_at=NULL,celery_task_id=NULL,updated_at=now() WHERE id=sqlc.arg(job)::text::uuid;

-- name: RenewUpgradeFiles :exec
UPDATE knowledge_fs_upgrade_file_leases SET status='active',expires_at=now()+interval '7 days'
WHERE job_id=sqlc.arg(job)::text::uuid AND released_at IS NULL;

-- The Python broker must be drained before cutover. Take over a previous
-- delivery only after its 600s hard limit and the 60s recovery margin.
-- name: ClaimUpgrade :one
WITH due AS (
 SELECT j.id,COALESCE(c.state,'')::text AS space_state,COALESCE(j.celery_task_id,'')::text AS prior
 FROM knowledge_fs_upgrade_jobs j LEFT JOIN knowledge_fs_control_spaces c
 ON c.tenant_id=j.tenant_id AND c.id=j.new_control_space_id
 WHERE j.status IN ('queued','running')
 AND (j.updated_at<=now()-interval '660 seconds' OR
      j.status='queued' AND (j.celery_task_id IS NULL OR
       (j.celery_task_id LIKE 'go:retry:%' AND j.updated_at<=now()-interval '5 seconds')))
 ORDER BY j.updated_at,j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED
)
UPDATE knowledge_fs_upgrade_jobs j SET status='running',updated_at=now(),
 celery_task_id=sqlc.arg(receipt)::text,attempt_count=attempt_count+1
FROM due WHERE j.id=due.id
RETURNING j.id::text AS job,j.tenant_id::text AS tenant,j.owner_account_id::text AS owner,
 j.old_dataset_id::text AS dataset,j.stage,COALESCE(j.new_control_space_id::text,'')::text AS control,
 j.config_snapshot,j.resolved_configuration,j.permission_snapshot,j.app_binding_snapshot,j.tag_ids_snapshot,
 j.total_sources,j.completed_sources,j.total_documents,j.completed_documents,due.space_state,due.prior;

-- name: FinishUpgradeStep :execrows
UPDATE knowledge_fs_upgrade_jobs SET status=sqlc.arg(outcome)::text,stage=sqlc.arg(next_stage)::text,
 celery_task_id=NULLIF(sqlc.arg(retry)::text,''),updated_at=now(),
 new_control_space_id=COALESCE(new_control_space_id,NULLIF(sqlc.arg(control)::text,'')::uuid),
 resolved_configuration=COALESCE(resolved_configuration,sqlc.narg(profile)::json),
 last_error_code=NULLIF(sqlc.arg(failure)::text,''),last_error_message=NULLIF(sqlc.arg(reason)::text,''),
 completed_at=CASE WHEN sqlc.arg(outcome)::text IN ('succeeded','failed') THEN now() ELSE NULL END
WHERE id=sqlc.arg(job)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND status='running' AND celery_task_id=sqlc.arg(receipt)::text AND stage=sqlc.arg(stage)::text
 AND updated_at>now()-interval '660 seconds'
 AND (sqlc.arg(outcome)::text<>'succeeded' OR (completed_sources=total_sources AND completed_documents=total_documents));

-- The parent delivery holds the job lock, including during item selection.
-- name: StartUpgradeSource :one
UPDATE knowledge_fs_upgrade_sources s SET status='processing',updated_at=now()
WHERE s.id=(SELECT i.id FROM knowledge_fs_upgrade_sources i
 WHERE i.job_id=sqlc.arg(job)::text::uuid AND i.tenant_id=sqlc.arg(tenant)::text::uuid
 AND i.status IN ('pending','processing') ORDER BY i.id LIMIT 1 FOR UPDATE)
RETURNING s.id::text AS id,s.payload_snapshot;

-- Resolve the legacy reference within its workspace. The regular import
-- path still checks credential visibility for the owner before using it.
-- name: UpgradeNotionCredential :one
WITH choices AS (
 SELECT id::text AS id,COALESCE(encrypted_credentials->>'workspace_id','') AS workspace,
 is_default,created_at,count(*) OVER() AS candidates
 FROM datasource_providers
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND plugin_id='langgenius/notion_datasource'
 AND provider='notion_datasource'
)
SELECT id FROM choices WHERE id=sqlc.arg(legacy)::text OR workspace=sqlc.arg(workspace_id)::text OR candidates=1
ORDER BY (id=sqlc.arg(legacy)::text) DESC,is_default DESC,created_at,id LIMIT 1;

-- name: FailUpgradeSource :execrows
UPDATE knowledge_fs_upgrade_sources SET status='failed',last_error_code=sqlc.arg(code)::text,
 last_error_message=sqlc.arg(message)::text,updated_at=now()
 WHERE id=sqlc.arg(item)::text::uuid AND job_id=sqlc.arg(job)::text::uuid AND status='processing';

-- name: CompleteUpgradeSource :execrows
WITH source AS (
 UPDATE knowledge_fs_upgrade_sources SET status='succeeded',updated_at=now(),
 new_connection_id=sqlc.arg(connection_id)::text::uuid,new_source_id=sqlc.arg(source_id)::text::uuid,
 initial_sync_task_id=NULLIF(sqlc.arg(workflow)::text,'')::uuid,
 last_error_code=NULLIF(sqlc.arg(warning)::text,''),
 last_error_message=CASE WHEN sqlc.arg(warning)::text<>'' THEN 'The Source exists; retry its first import in KnowledgeFS' END
 WHERE id=sqlc.arg(item)::text::uuid AND job_id=sqlc.arg(job)::text::uuid AND status='processing'
 RETURNING job_id,source_key
), docs AS (
 UPDATE knowledge_fs_upgrade_documents d SET status='succeeded',updated_at=now()
 FROM source s WHERE d.job_id=s.job_id AND d.source_key=s.source_key AND d.status<>'succeeded'
 RETURNING d.id
)
UPDATE knowledge_fs_upgrade_jobs j SET completed_sources=completed_sources+1,
 completed_documents=completed_documents+(SELECT count(*)::int FROM docs)
FROM source s WHERE j.id=s.job_id;

-- name: StartUpgradeDocument :one
UPDATE knowledge_fs_upgrade_documents d SET status='processing',updated_at=now()
WHERE d.id=(SELECT i.id FROM knowledge_fs_upgrade_documents i
 WHERE i.job_id=sqlc.arg(job)::text::uuid AND i.tenant_id=sqlc.arg(tenant)::text::uuid
 AND i.data_source_type='upload_file' AND i.status IN ('pending','processing')
 ORDER BY i.id LIMIT 1 FOR UPDATE)
RETURNING d.id::text AS id,COALESCE(d.old_upload_file_id::text,'')::text AS upload_id,
 COALESCE(d.staged_upload_id::text,'')::text AS staged_id;

-- Commit the local stage reference before starting the remote upload.
-- name: RememberUpgradeStage :execrows
WITH owned AS (
 SELECT id FROM knowledge_fs_upgrade_jobs WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=sqlc.arg(job)::text::uuid AND status='running' AND stage='submitting_documents'
 AND celery_task_id=sqlc.arg(receipt)::text AND updated_at>now()-interval '660 seconds' FOR UPDATE
)
UPDATE knowledge_fs_upgrade_documents d SET staged_upload_id=sqlc.arg(upload)::text::uuid,updated_at=now()
FROM owned WHERE d.job_id=owned.id AND d.id=sqlc.arg(item)::text::uuid AND d.status='processing'
 AND d.staged_upload_id IS NULL;

-- name: FailUpgradeDocument :execrows
UPDATE knowledge_fs_upgrade_documents SET status='failed',last_error_code=sqlc.arg(code)::text,
 last_error_message=sqlc.arg(message)::text,updated_at=now()
 WHERE id=sqlc.arg(item)::text::uuid AND job_id=sqlc.arg(job)::text::uuid AND status='processing';

-- name: CompleteUpgradeDocument :execrows
WITH finished AS (
 UPDATE knowledge_fs_upgrade_documents d SET status='succeeded',updated_at=now(),
 new_document_asset_id=sqlc.arg(asset)::text::uuid,new_logical_document_id=sqlc.arg(logical)::text::uuid,
 compilation_job_id=NULLIF(sqlc.arg(compilation)::text,'')::uuid
 WHERE d.id=sqlc.arg(item)::text::uuid AND d.job_id=sqlc.arg(job)::text::uuid AND d.status='processing'
 AND d.staged_upload_id IS NOT NULL
 RETURNING d.job_id,d.id,d.old_upload_file_id
), released AS (
 UPDATE knowledge_fs_upgrade_file_leases l SET status='released',released_at=now(),updated_at=now()
 FROM finished f WHERE l.job_id=f.job_id AND l.old_upload_file_id=f.old_upload_file_id AND l.released_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM knowledge_fs_upgrade_documents i
  WHERE i.job_id=f.job_id AND i.old_upload_file_id=f.old_upload_file_id AND i.id<>f.id AND i.status<>'succeeded')
)
UPDATE knowledge_fs_upgrade_jobs j SET completed_documents=completed_documents+1
FROM finished f WHERE j.id=f.job_id;

-- Reconciliation has a separate lease and never changes a successful
-- handoff back to running. It also adopts expired broker deliveries.
-- name: ClaimUpgradeReconciliation :one
WITH due AS (
 SELECT j.id FROM knowledge_fs_upgrade_jobs j
 WHERE j.status='succeeded' AND j.new_control_space_id IS NOT NULL
 AND (j.reconciliation_lease_expires_at IS NULL OR j.reconciliation_lease_expires_at<=now())
 AND EXISTS(SELECT 1 FROM knowledge_fs_upgrade_documents d
  WHERE d.tenant_id=j.tenant_id AND d.job_id=j.id AND d.status='succeeded' AND d.state_reconciled_at IS NULL)
 ORDER BY j.updated_at,j.id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE knowledge_fs_upgrade_jobs j
SET reconciliation_task_id=sqlc.arg(receipt)::text,reconciliation_started_at=now(),
 reconciliation_lease_expires_at=now()+interval '660 seconds',updated_at=now()
FROM due WHERE due.id=j.id
RETURNING j.id::text AS job,j.tenant_id::text AS tenant,j.owner_account_id::text AS owner,
 COALESCE(j.new_control_space_id::text,'')::text AS control,j.config_snapshot;

-- name: UnreconciledUpgradeDocuments :many
SELECT d.id::text AS id,d.data_source_type AS kind,d.data_source_info,d.metadata_snapshot,
 d.desired_enabled,(d.availability_reconciled_at IS NOT NULL)::boolean AS applied,
 COALESCE(d.new_document_asset_id::text,'')::text AS asset,
 COALESCE(d.new_logical_document_id::text,'')::text AS logical,
 COALESCE(s.new_source_id::text,'')::text AS source
FROM knowledge_fs_upgrade_documents d LEFT JOIN knowledge_fs_upgrade_sources s
 ON s.tenant_id=d.tenant_id AND s.job_id=d.job_id AND s.source_key=d.source_key
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.job_id=sqlc.arg(job)::text::uuid
 AND d.status='succeeded' AND d.state_reconciled_at IS NULL
ORDER BY d.state_reconcile_attempt_count,d.id;

-- name: RecordUpgradeDocument :execrows
WITH owned AS (
 SELECT id FROM knowledge_fs_upgrade_jobs WHERE id=sqlc.arg(job)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND status='succeeded' AND reconciliation_task_id=sqlc.arg(receipt)::text AND reconciliation_lease_expires_at>now() FOR UPDATE
)
UPDATE knowledge_fs_upgrade_documents d SET
 new_logical_document_id=COALESCE(NULLIF(sqlc.arg(logical)::text,'')::uuid,d.new_logical_document_id),
 availability_reconciled_at=COALESCE(d.availability_reconciled_at,
   CASE WHEN sqlc.arg(available)::boolean OR sqlc.arg(finished)::boolean THEN now() END),
 state_reconciled_at=CASE WHEN sqlc.arg(finished)::boolean THEN now() END,
 state_reconcile_error=CASE WHEN sqlc.arg(finished)::boolean THEN NULL
   ELSE COALESCE(NULLIF(sqlc.arg(failure)::text,''),d.state_reconcile_error) END,
 state_reconcile_attempt_count=state_reconcile_attempt_count+
   CASE WHEN sqlc.arg(finished)::boolean OR sqlc.arg(failure)::text<>'' THEN 1 ELSE 0 END,
 updated_at=now()
FROM owned WHERE d.id=sqlc.arg(item)::text::uuid AND d.job_id=owned.id AND d.tenant_id=sqlc.arg(tenant)::text::uuid
 AND d.status='succeeded' AND d.state_reconciled_at IS NULL;

-- name: ReleaseUpgradeReconciliation :execrows
UPDATE knowledge_fs_upgrade_jobs SET reconciliation_task_id=NULL,reconciliation_started_at=NULL,
 reconciliation_lease_expires_at=now()+interval '60 seconds',updated_at=now()
WHERE id=sqlc.arg(job)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND status='succeeded' AND reconciliation_task_id=sqlc.arg(receipt)::text AND reconciliation_lease_expires_at>now();
