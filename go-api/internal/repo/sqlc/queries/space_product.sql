-- Service credentials are scoped by the live binding set. A dataset-only
-- binding also makes this key restricted. Re-check it under the workspace
-- and authorization locks instead of relying on the initial bearer lookup.
-- name: AuthorizeProductKey :one
SELECT c.knowledge_space_id::text AS remote,c.knowledge_space_revision
FROM knowledge_fs_control_spaces c
JOIN knowledge_fs_authorization_revisions r ON r.tenant_id=c.tenant_id AND r.control_space_id=c.id
JOIN knowledge_fs_external_access_policies p ON p.tenant_id=c.tenant_id AND p.control_space_id=c.id AND p.service_api_enabled
JOIN api_tokens k ON k.tenant_id=c.tenant_id AND k.type='dataset' AND k.id=sqlc.arg(credential)::text::uuid
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(control)::text::uuid
 AND c.state='active' AND c.knowledge_space_id IS NOT NULL
 AND (NOT EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id)
 OR EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id AND b.control_space_id=c.id))
FOR SHARE OF c,p,k;

-- A valid workspace-scoped key with no matching control space or revision
-- has no Service API profile. A matching but inaccessible space is a 403.
-- name: ProductKeyRegistration :one
SELECT EXISTS(SELECT 1 FROM knowledge_fs_authorization_revisions r
 JOIN knowledge_fs_control_spaces c ON c.id=r.control_space_id AND c.tenant_id=r.tenant_id
 JOIN api_tokens k ON k.tenant_id=r.tenant_id AND k.type='dataset' AND k.id=sqlc.arg(credential)::text::uuid
 WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.control_space_id=sqlc.arg(control)::text::uuid);

-- name: ProductToken :one
SELECT id::text AS credential,coalesce(tenant_id::text,'')::text AS tenant
FROM api_tokens WHERE token=sqlc.arg(secret) AND type='dataset';
