-- name: ActiveSpaceCutover :one
SELECT id::text FROM knowledge_fs_workspace_cutover_ledgers
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase IN ('cutover','observing','ready_for_cleanup')
 AND cutover_at IS NOT NULL AND rolled_back_at IS NULL AND product_routes_enabled AND capability_v2_enabled
 AND integrated_mode_enabled AND legacy_acl_read_only FOR SHARE;

-- name: LockSpaceRevision :one
UPDATE knowledge_fs_authorization_revisions SET updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
RETURNING membership_epoch,space_acl_epoch,external_access_epoch,content_policy_revision;

-- name: SpaceAvailabilityPending :one
SELECT EXISTS(SELECT 1 FROM knowledge_fs_upgrade_jobs j JOIN knowledge_fs_upgrade_documents d
 ON d.job_id=j.id AND d.tenant_id=j.tenant_id
 WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.new_control_space_id=sqlc.arg(control)::text::uuid
 AND NOT d.desired_enabled AND d.availability_reconciled_at IS NULL);

-- name: IssuableAppSpace :one
SELECT c.knowledge_space_id::text AS space
FROM knowledge_fs_control_spaces c
JOIN app_knowledge_fs_space_joins j ON j.tenant_id=c.tenant_id AND j.control_space_id=c.id
JOIN apps a ON a.id=j.app_id AND a.tenant_id=j.tenant_id AND a.status='normal'
JOIN knowledge_fs_external_access_policies p ON p.tenant_id=c.tenant_id AND p.control_space_id=c.id
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(control)::text::uuid AND c.state='active'
 AND c.knowledge_space_id IS NOT NULL AND j.app_id=sqlc.arg(app)::text::uuid AND j.status='active'
 AND j.join_type=sqlc.arg(channel)::text
 AND ((j.join_type='agent' AND a.mode='agent' AND p.agent_enabled)
   OR (j.join_type='workflow' AND a.mode IN ('workflow','advanced-chat') AND p.workflow_enabled))
FOR SHARE OF c,j,p,a;

-- name: IssuablePreviewSpace :one
SELECT c.knowledge_space_id::text AS space
FROM knowledge_fs_control_spaces c
JOIN tenant_account_joins j ON j.tenant_id=c.tenant_id AND j.account_id=sqlc.arg(actor)::text::uuid
JOIN accounts u ON u.id=j.account_id AND u.status='active'
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(control)::text::uuid AND c.state='active'
 AND c.knowledge_space_id IS NOT NULL
 AND (c.owner_account_id=j.account_id OR c.visibility='all_team_members'
  OR (c.visibility='partial_members' AND EXISTS (
    SELECT 1 FROM knowledge_fs_control_space_permissions g
    WHERE g.tenant_id=c.tenant_id AND g.control_space_id=c.id AND g.account_id=j.account_id
     AND g.status='active' AND g.role IN ('owner','editor','viewer'))))
FOR SHARE OF c,j,u;

-- name: RecordSpaceGrant :execrows
INSERT INTO knowledge_fs_capability_issuance_reservations
 (id,tenant_id,control_space_id,grant_id,trace_id,subject,caller_kind,request_summary,status,
 issued_at,token_expires_at,cleanup_after,row_version,created_at,updated_at)
VALUES (sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,sqlc.arg(grant_id)::text::uuid,
 sqlc.arg(trace_id),sqlc.arg(subject),sqlc.arg(channel),sqlc.arg(summary)::json,'issued',
 sqlc.arg(issued)::timestamp,sqlc.arg(expires)::timestamp,sqlc.arg(expires)::timestamp + INTERVAL '1 day',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);

-- name: AuditSpaceGrant :execrows
INSERT INTO knowledge_fs_capability_issuance_audits
 (id,tenant_id,control_space_id,trace_id,jti_hash,claims_summary,created_at,updated_at)
SELECT sqlc.arg(id)::text::uuid,c.tenant_id,c.id,sqlc.arg(trace_id)::text,
 sqlc.arg(jti_hash)::text,sqlc.arg(summary)::json,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP
FROM knowledge_fs_control_spaces c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(control)::text::uuid
 AND (sqlc.arg(remote)::text='' OR c.knowledge_space_id IS NULL OR c.knowledge_space_id::text=sqlc.arg(remote)::text);

-- name: ActiveSpaceImageKey :one
SELECT EXISTS (SELECT 1 FROM api_tokens k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid
 AND k.id=sqlc.arg(credential)::text::uuid AND k.type='dataset') AS active;

-- name: LockKnowledgeGrantSpaces :many
-- Personal connections run as the account. Check their narrower selection
-- in the same transaction as the interactive visibility and revision locks.
SELECT c.id::text AS control,c.knowledge_space_id::text AS space,
 r.membership_epoch,r.space_acl_epoch,r.external_access_epoch,r.content_policy_revision
FROM oauth_grants g JOIN knowledge_agent_grant_spaces s
 ON s.grant_id=g.id AND s.tenant_id=g.tenant_id
JOIN knowledge_fs_control_spaces c ON c.tenant_id=s.tenant_id AND c.id=s.control_space_id
JOIN knowledge_fs_authorization_revisions r ON r.tenant_id=c.tenant_id AND r.control_space_id=c.id
JOIN tenant_account_joins j ON j.tenant_id=g.tenant_id AND j.account_id=g.account_id
JOIN accounts u ON u.id=j.account_id AND u.status='active'
LEFT JOIN knowledge_agent_workspace_settings w ON w.tenant_id=g.tenant_id
LEFT JOIN knowledge_fs_external_access_policies p
 ON p.tenant_id=s.tenant_id AND p.control_space_id=s.control_space_id
WHERE g.id=sqlc.arg(grant_id)::text::uuid AND g.account_id=sqlc.arg(actor)::text::uuid
 AND g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.resource=sqlc.arg(resource)
 AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at>now())
 AND s.control_space_id=ANY(sqlc.arg(controls)::text[]::uuid[])
 AND coalesce(w.enabled,true) AND coalesce(p.personal_agent_enabled,true)
 AND c.state='active' AND c.knowledge_space_id IS NOT NULL
 AND (c.owner_account_id=j.account_id OR c.visibility='all_team_members'
  OR (c.visibility='partial_members' AND EXISTS (
    SELECT 1 FROM knowledge_fs_control_space_permissions perm
    WHERE perm.tenant_id=c.tenant_id AND perm.control_space_id=c.id AND perm.account_id=j.account_id
     AND perm.status='active' AND perm.role IN ('owner','editor','viewer'))))
ORDER BY c.id FOR UPDATE OF r FOR SHARE OF g,s,c,j,u;

-- Summary permissions derive from the console account, independent of any
-- personal agent. Lock in stable order, then restore the requested order.
-- name: ShareSummarySpaces :many
SELECT c.id::text AS control,c.knowledge_space_id::text AS space,
 r.membership_epoch,r.space_acl_epoch,r.external_access_epoch,r.content_policy_revision
FROM knowledge_fs_control_spaces c
JOIN knowledge_fs_authorization_revisions r ON r.tenant_id=c.tenant_id AND r.control_space_id=c.id
JOIN tenant_account_joins j ON j.tenant_id=c.tenant_id AND j.account_id=sqlc.arg(actor)::text::uuid
JOIN accounts u ON u.id=j.account_id AND u.status='active'
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=ANY(sqlc.arg(controls)::text[]::uuid[])
 AND c.state='active' AND c.knowledge_space_id IS NOT NULL
 AND (c.owner_account_id=j.account_id OR c.visibility='all_team_members'
  OR (c.visibility='partial_members' AND EXISTS (
    SELECT 1 FROM knowledge_fs_control_space_permissions g
    WHERE g.tenant_id=c.tenant_id AND g.control_space_id=c.id AND g.account_id=j.account_id
     AND g.status='active' AND g.role IN ('owner','editor','viewer'))))
ORDER BY c.id FOR SHARE OF r,c,j,u;
-- name: RenewSpaceGrant :execrows
-- A slow file reader may outlive the first token. Preserve its grant
-- only if both authorization and the bound resource are still identical.
UPDATE knowledge_fs_capability_issuance_reservations
SET issued_at = sqlc.arg(issued)::timestamp,
    token_expires_at = sqlc.arg(expires)::timestamp,
    cleanup_after = sqlc.arg(expires)::timestamp + INTERVAL '1 day',
    row_version = row_version + 1, updated_at = CURRENT_TIMESTAMP
WHERE tenant_id = sqlc.arg(tenant)::text::uuid AND control_space_id = sqlc.arg(control)::text::uuid
  AND grant_id = sqlc.arg(grant_id)::text::uuid AND trace_id = sqlc.arg(trace_id)
  AND subject = sqlc.arg(subject) AND caller_kind = sqlc.arg(channel)
  AND status = 'issued' AND request_summary::jsonb = sqlc.arg(summary)::jsonb;
