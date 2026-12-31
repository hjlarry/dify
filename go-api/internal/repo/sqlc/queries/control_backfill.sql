-- name: RecordControlIssue :exec
INSERT INTO knowledge_fs_migration_issues (id,tenant_id,ledger_id,issue_key,kind,resource_type,resource_id,details,created_at)
VALUES(gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(ledger)::text::uuid,sqlc.arg(issue_key),
 sqlc.arg(kind),sqlc.arg(resource)::text,sqlc.arg(resource_id)::text,sqlc.arg(details)::json,clock_timestamp() AT TIME ZONE 'UTC')
ON CONFLICT (tenant_id,ledger_id,issue_key) DO NOTHING;

-- name: RecordControlQuarantine :exec
INSERT INTO knowledge_fs_migration_quarantine (id,tenant_id,ledger_id,source_kind,source_id,reason_code,disposition,details,created_at)
VALUES(gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(ledger)::text::uuid,sqlc.arg(kind),
 sqlc.arg(source),sqlc.arg(reason),sqlc.arg(disposition),sqlc.arg(details)::json,clock_timestamp() AT TIME ZONE 'UTC')
ON CONFLICT (tenant_id,ledger_id,source_kind,source_id) DO NOTHING;

-- name: CountOpenControlIssues :one
SELECT count(*) FROM knowledge_fs_migration_issues
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid AND status='open';

-- name: CompleteControlBackfill :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers
SET phase='backfill',cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='inventory' AND cas_version=sqlc.arg(version);

-- name: RegisterBackfillSpace :one
INSERT INTO knowledge_fs_control_spaces
 (id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,knowledge_space_revision,visibility,state,lifecycle_operation_id)
VALUES(gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(owner_id)::text::uuid,sqlc.arg(provision),
 sqlc.arg(remote)::text::uuid,sqlc.arg(revision)::bigint,sqlc.arg(visibility),'active',sqlc.arg(operation)::text::uuid)
RETURNING id::text;

-- name: RefreshBackfillSpace :exec
UPDATE knowledge_fs_control_spaces SET knowledge_space_revision=sqlc.arg(revision)::bigint,
 visibility=sqlc.arg(visibility),resource_version=resource_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
 AND (knowledge_space_revision,visibility) IS DISTINCT FROM (sqlc.arg(revision)::bigint,sqlc.arg(visibility));

-- name: BackfillControlRevision :exec
INSERT INTO knowledge_fs_authorization_revisions AS r
 (id,tenant_id,control_space_id,membership_epoch,space_acl_epoch,external_access_epoch,content_policy_revision,revoke_sequence)
VALUES(gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,
 sqlc.arg(membership),sqlc.arg(acl),sqlc.arg(external_epoch),sqlc.arg(policy),0)
ON CONFLICT(tenant_id,control_space_id) DO UPDATE SET
 membership_epoch=excluded.membership_epoch,space_acl_epoch=excluded.space_acl_epoch,
 external_access_epoch=excluded.external_access_epoch,content_policy_revision=excluded.content_policy_revision,
 updated_at=now()
WHERE (r.membership_epoch,r.space_acl_epoch,r.external_access_epoch,r.content_policy_revision)
 IS DISTINCT FROM (excluded.membership_epoch,excluded.space_acl_epoch,excluded.external_access_epoch,excluded.content_policy_revision);

-- name: BackfillControlPermission :one
WITH inserted AS (
 INSERT INTO knowledge_fs_control_space_permissions
  (id,tenant_id,control_space_id,account_id,role,granted_by_account_id)
 VALUES(gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,sqlc.arg(account)::text::uuid,sqlc.arg(role),sqlc.arg(owner_id)::text::uuid)
 ON CONFLICT(tenant_id,control_space_id,account_id) DO NOTHING RETURNING id
), changed AS (
 UPDATE knowledge_fs_control_space_permissions SET role=sqlc.arg(role),revision=revision+1,updated_at=now()
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
 AND account_id=sqlc.arg(account)::text::uuid AND role<>sqlc.arg(role)
)
SELECT count(*) FROM inserted;

-- name: BackfillControlPolicy :exec
INSERT INTO knowledge_fs_external_access_policies AS p
 (id,tenant_id,control_space_id,service_api_enabled,agent_enabled,workflow_enabled,mcp_enabled)
VALUES(gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,
 sqlc.arg(enabled)::boolean,sqlc.arg(enabled)::boolean,sqlc.arg(enabled)::boolean,false)
ON CONFLICT(tenant_id,control_space_id) DO UPDATE SET service_api_enabled=excluded.service_api_enabled,
 agent_enabled=excluded.agent_enabled,workflow_enabled=excluded.workflow_enabled,mcp_enabled=false,
 revision=p.revision+1,updated_at=now()
WHERE (p.service_api_enabled,p.agent_enabled,p.workflow_enabled,p.mcp_enabled)
 IS DISTINCT FROM (excluded.service_api_enabled,excluded.agent_enabled,excluded.workflow_enabled,false);
