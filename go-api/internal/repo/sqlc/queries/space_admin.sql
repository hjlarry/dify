-- The console authorizes against the current Dify owner and sharing mode.
-- Private spaces keep explicit selections but those selections are dormant.
-- name: AdministerSpace :one
SELECT c.id::text AS id,c.owner_account_id::text AS owner,coalesce(c.knowledge_space_id::text,'')::text AS remote,
 c.knowledge_space_revision,c.resource_version,c.visibility,c.state,
 CASE WHEN c.owner_account_id=j.account_id THEN 'owner'
      WHEN c.visibility='only_me' THEN ''
      WHEN p.role IS NOT NULL THEN p.role
      WHEN c.visibility='all_team_members' THEN 'viewer'
      ELSE '' END::text AS local_role
FROM knowledge_fs_control_spaces c
JOIN tenant_account_joins j ON j.tenant_id=c.tenant_id AND j.account_id=sqlc.arg(actor)::text::uuid
JOIN accounts u ON u.id=j.account_id AND u.status='active'
LEFT JOIN knowledge_fs_control_space_permissions p ON p.tenant_id=c.tenant_id AND p.control_space_id=c.id
 AND p.account_id=j.account_id AND p.status='active'
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(control)::text::uuid
FOR SHARE OF c,j,u;

-- name: ListSpaceMembers :many
SELECT account_id::text AS account,role,status,revision
FROM knowledge_fs_control_space_permissions
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
ORDER BY account_id;

-- name: CheckSpaceMembers :one
SELECT count(*) FROM tenant_account_joins
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND account_id=ANY(sqlc.arg(members)::text[]::uuid[]);

-- name: RevokeSpaceMembers :exec
UPDATE knowledge_fs_control_space_permissions
SET status='revoked',revision=revision+1,revoked_at=now(),revoked_by_account_id=sqlc.arg(actor)::text::uuid,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
 AND account_id<>sqlc.arg(owner)::text::uuid AND status='active'
 AND NOT (account_id=ANY(sqlc.arg(members)::text[]::uuid[]));

-- name: GrantSpaceMembers :exec
INSERT INTO knowledge_fs_control_space_permissions AS p
 (id,tenant_id,control_space_id,account_id,role,granted_by_account_id)
SELECT gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,
 m.account_id::uuid,m.role,sqlc.arg(actor)::text::uuid
FROM jsonb_to_recordset(sqlc.arg(members)::jsonb) AS m(account_id text,role text)
ON CONFLICT (tenant_id,control_space_id,account_id) DO UPDATE SET
 role=excluded.role,status='active',revision=p.revision+1,revoked_at=NULL,revoked_by_account_id=NULL,updated_at=now()
WHERE p.role<>excluded.role OR p.status<>'active';

-- name: AdvanceSpacePolicy :execrows
UPDATE knowledge_fs_authorization_revisions
SET space_acl_epoch=space_acl_epoch+sqlc.arg(acl_delta)::bigint,
 external_access_epoch=external_access_epoch+sqlc.arg(external_delta)::bigint,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid;

-- name: SpaceExternalPolicy :one
SELECT service_api_enabled,agent_enabled,workflow_enabled,mcp_enabled,personal_agent_enabled,revision
FROM knowledge_fs_external_access_policies
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid;

-- name: SaveSpaceExternalPolicy :exec
INSERT INTO knowledge_fs_external_access_policies
 (id,tenant_id,control_space_id,service_api_enabled,agent_enabled,workflow_enabled,mcp_enabled,
 personal_agent_enabled,revision,updated_by_account_id)
VALUES(gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,
 sqlc.arg(service),sqlc.arg(agent),sqlc.arg(workflow),sqlc.arg(mcp),sqlc.arg(personal),
 sqlc.arg(revision),nullif(sqlc.arg(actor)::text,'')::uuid)
ON CONFLICT (tenant_id,control_space_id) DO UPDATE SET
 service_api_enabled=excluded.service_api_enabled,agent_enabled=excluded.agent_enabled,
 workflow_enabled=excluded.workflow_enabled,mcp_enabled=excluded.mcp_enabled,
 personal_agent_enabled=excluded.personal_agent_enabled,revision=excluded.revision,
 updated_by_account_id=excluded.updated_by_account_id,updated_at=now();

-- name: SetSpaceVisibility :exec
UPDATE knowledge_fs_control_spaces
SET visibility=sqlc.arg(visibility)::text,resource_version=resource_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid;

-- name: SetSpaceBackground :exec
UPDATE knowledge_fs_control_spaces
SET icon_background=sqlc.arg(background)::text,resource_version=resource_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
 AND icon_background<>sqlc.arg(background)::text;

-- name: LockSpaceRegistration :one
SELECT knowledge_space_revision FROM knowledge_fs_control_spaces
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
 AND knowledge_space_id=sqlc.arg(remote)::text::uuid AND state='active' FOR UPDATE;

-- name: AdvanceSpaceRevision :exec
UPDATE knowledge_fs_control_spaces
SET knowledge_space_revision=sqlc.arg(revision)::bigint,resource_version=resource_version+1,
 last_synced_at=now(),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid;
