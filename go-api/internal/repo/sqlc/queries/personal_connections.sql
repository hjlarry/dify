-- name: VerifyConnectionGuest :one
SELECT coalesce(a.workflow_id::text,'')::text AS workflow
FROM apps a JOIN end_users u ON u.app_id=a.id AND u.tenant_id=a.tenant_id
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.status='normal' AND a.enable_site AND a.mode IN ('workflow','advanced-chat')
 AND u.id=sqlc.arg(visitor)::text::uuid AND u.type='browser' AND u.account_id IS NULL;

-- name: GuestConnectionPage :many
SELECT c.id::text AS id,c.name,c.provider,c.credential_type,c.status,c.account_label,
 c.expires_at,c.created_at,c.updated_at,c.last_active_at,
 (c.oauth_client_fingerprint IS NULL OR c.oauth_plugin_unique_identifier IS NULL)::boolean AS incomplete
FROM end_user_connections c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.account_id IS NULL AND c.end_user_id=sqlc.arg(visitor)::text::uuid
 AND (sqlc.arg(provider)::text='' OR c.provider=sqlc.arg(provider))
 AND (sqlc.arg(cursor_id)::text='' OR c.id>nullif(sqlc.arg(cursor_id)::text,'')::uuid)
ORDER BY c.id LIMIT sqlc.arg(page_size);

-- name: OwnedGuestConnection :one
SELECT * FROM end_user_connections
WHERE id=sqlc.arg(connection)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND account_id IS NULL AND end_user_id=sqlc.arg(visitor)::text::uuid;

-- name: GuestWorkflowGraph :one
SELECT w.graph,a.mode FROM workflows w JOIN apps a ON a.id=w.app_id AND a.tenant_id=w.tenant_id
WHERE w.id=sqlc.arg(workflow)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
 AND w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.version<>'draft';

-- name: GuestConnectionConversation :one
SELECT id::text FROM conversations
WHERE id=sqlc.arg(conversation)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND mode='advanced-chat' AND from_source='api' AND from_end_user_id=sqlc.arg(visitor)::text::uuid
 AND from_account_id IS NULL AND NOT is_deleted AND status='normal' AND (invoke_from IS NULL OR invoke_from='web-app');

-- The app cannot change publication or be disabled while the visitor's
-- selections are committed. Serialize mutations per guest, not per app.
-- name: LockConnectionGuest :one
SELECT coalesce(a.workflow_id::text,'')::text AS workflow
FROM apps a JOIN end_users u ON u.app_id=a.id AND u.tenant_id=a.tenant_id
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.status='normal' AND a.enable_site AND a.mode IN ('workflow','advanced-chat')
 AND u.id=sqlc.arg(visitor)::text::uuid AND u.type='browser' AND u.account_id IS NULL
FOR SHARE OF a FOR UPDATE OF u;

-- name: GuestCredentialNames :many
SELECT name FROM end_user_connections
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND account_id IS NULL AND end_user_id=sqlc.arg(visitor)::text::uuid
 AND provider=sqlc.arg(provider) AND credential_type=sqlc.arg(kind);

-- name: AcceptGuestRevision :exec
INSERT INTO end_user_connection_revision_acceptances
(id,tenant_id,app_id,end_user_id,revision_id,reason,source_revision_id)
VALUES (sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(visitor)::text::uuid,
 sqlc.arg(revision)::text::uuid,sqlc.arg(reason),nullif(sqlc.arg(source)::text,'')::uuid)
ON CONFLICT (tenant_id,app_id,end_user_id,revision_id) DO NOTHING;

-- name: AddGuestAPIKey :one
INSERT INTO end_user_connections
(id,tenant_id,end_user_id,provider,credential_type,name,encrypted_credentials,status)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(visitor)::text::uuid,
 sqlc.arg(provider),'api-key',sqlc.arg(name),sqlc.arg(sealed),'connected')
RETURNING *;

-- name: UpdateGuestConnection :one
UPDATE end_user_connections SET
 name=coalesce(nullif(sqlc.arg(name)::text,''),name),
 encrypted_credentials=coalesce(nullif(sqlc.arg(sealed)::text,''),encrypted_credentials),
 status=coalesce(nullif(sqlc.arg(state)::text,''),status),
 revision=revision+1,updated_at=clock_timestamp() AT TIME ZONE 'UTC',
 last_active_at=CASE WHEN sqlc.arg(touch)::boolean THEN greatest(last_active_at,clock_timestamp() AT TIME ZONE 'UTC') ELSE last_active_at END
WHERE id=sqlc.arg(connection)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND account_id IS NULL AND end_user_id=sqlc.arg(visitor)::text::uuid AND revision=sqlc.arg(expected)
 AND (sqlc.arg(sealed)::text='' OR credential_type='api-key')
RETURNING *;

-- name: DeleteGuestConnection :execrows
DELETE FROM end_user_connections
WHERE id=sqlc.arg(connection)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND account_id IS NULL AND end_user_id=sqlc.arg(visitor)::text::uuid AND revision=sqlc.arg(expected);

-- name: LockGuestWorkspaceClient :one
SELECT id::text,encrypted_oauth_params FROM tool_oauth_tenant_clients
WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND plugin_id=sqlc.arg(plugin) AND provider=sqlc.arg(provider) AND enabled
FOR UPDATE;

-- name: LockGuestPlatformClient :one
SELECT id::text,encrypted_oauth_params FROM tool_oauth_system_clients
WHERE plugin_id=sqlc.arg(plugin) AND provider=sqlc.arg(provider)
FOR UPDATE;

-- name: AddGuestGrant :one
INSERT INTO end_user_connections
(id,tenant_id,end_user_id,provider,credential_type,name,encrypted_credentials,status,
 oauth_client_source,oauth_client_configuration_id,oauth_client_id,oauth_client_fingerprint,
 oauth_plugin_unique_identifier,expires_at,account_label)
VALUES (sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(visitor)::text::uuid,
 sqlc.arg(provider),'oauth2',sqlc.arg(name),sqlc.arg(sealed),'connected',
 sqlc.arg(source)::text,sqlc.arg(configuration)::text::uuid,sqlc.narg(client)::text,sqlc.arg(fingerprint)::text,
 sqlc.arg(artifact)::text,sqlc.narg(expires)::timestamp,sqlc.narg(label)::text)
RETURNING *;

-- name: RenewGuestGrant :one
UPDATE end_user_connections SET encrypted_credentials=sqlc.arg(sealed),status='connected',
 oauth_client_source=sqlc.arg(source)::text,oauth_client_configuration_id=sqlc.arg(configuration)::text::uuid,
 oauth_client_id=sqlc.narg(client)::text,oauth_client_fingerprint=sqlc.arg(fingerprint)::text,
 oauth_plugin_unique_identifier=sqlc.arg(artifact)::text,expires_at=sqlc.narg(expires)::timestamp,account_label=sqlc.narg(label)::text,
 revision=revision+1,updated_at=clock_timestamp() AT TIME ZONE 'UTC',
 last_active_at=greatest(last_active_at,clock_timestamp() AT TIME ZONE 'UTC')
WHERE id=sqlc.arg(connection)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND account_id IS NULL AND end_user_id=sqlc.arg(visitor)::text::uuid AND revision=sqlc.arg(expected)
 AND provider=sqlc.arg(provider) AND credential_type='oauth2'
RETURNING *;

-- name: CheckGuestGrant :one
UPDATE end_user_connections SET
 encrypted_credentials=coalesce(nullif(sqlc.arg(sealed)::text,''),encrypted_credentials),
 expires_at=CASE WHEN sqlc.arg(sealed)::text='' THEN expires_at ELSE sqlc.narg(expires)::timestamp END,
 account_label=coalesce(sqlc.narg(label)::text,account_label),
 status=sqlc.arg(state)::text,
 revision=revision+CASE WHEN sqlc.arg(sealed)::text<>'' OR status<>sqlc.arg(state)::text THEN 1 ELSE 0 END,
 updated_at=CASE WHEN sqlc.arg(sealed)::text<>'' OR status<>sqlc.arg(state)::text THEN clock_timestamp() AT TIME ZONE 'UTC' ELSE updated_at END
WHERE id=sqlc.arg(connection)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND account_id IS NULL AND end_user_id=sqlc.arg(visitor)::text::uuid AND revision=sqlc.arg(expected)
 AND provider=sqlc.arg(provider) AND credential_type='oauth2'
 AND oauth_client_source=sqlc.arg(source)::text AND oauth_client_configuration_id=sqlc.arg(configuration)::text::uuid
 AND oauth_client_id IS NOT DISTINCT FROM sqlc.narg(client)::text AND oauth_client_fingerprint=sqlc.arg(fingerprint)::text
RETURNING *;

-- name: GuestChoices :many
SELECT node_id,connection_id::text AS connection_id
FROM app_connections
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND end_user_id=sqlc.arg(visitor)::text::uuid AND sqlc.arg(conversation)::text=''
UNION ALL
SELECT node_id,connection_id::text AS connection_id
FROM session_connections
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND session_id=nullif(sqlc.arg(conversation)::text,'')::uuid
ORDER BY node_id;

-- name: GuestApprovedContracts :many
SELECT r.snapshot,r.fingerprint
FROM end_user_connection_revision_acceptances a
JOIN end_user_connection_revisions r ON r.id=a.revision_id AND r.tenant_id=a.tenant_id AND r.app_id=a.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.app_id=sqlc.arg(app)::text::uuid
 AND a.end_user_id=sqlc.arg(visitor)::text::uuid ORDER BY a.created_at DESC;

-- name: GuestConnectionDetails :many
SELECT id,tenant_id,account_id,end_user_id,provider,credential_type,name,''::text AS encrypted_credentials,
 status,oauth_client_source,oauth_client_configuration_id,oauth_client_id,oauth_client_fingerprint,
 oauth_plugin_unique_identifier,expires_at,account_label,revision,last_active_at,created_at,updated_at
FROM end_user_connections
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND account_id IS NULL
 AND end_user_id=sqlc.arg(visitor)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: LockGuestChoice :one
SELECT id::text FROM end_user_connections
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND account_id IS NULL
 AND end_user_id=sqlc.arg(visitor)::text::uuid AND id=sqlc.arg(connection)::text::uuid
 AND revision=sqlc.arg(expected) AND provider=sqlc.arg(provider)
FOR UPDATE;

-- name: LockGuestConversation :one
SELECT id::text FROM conversations
WHERE id=sqlc.arg(conversation)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND mode='advanced-chat' AND from_source='api' AND from_end_user_id=sqlc.arg(visitor)::text::uuid
 AND from_account_id IS NULL AND NOT is_deleted AND status='normal' AND (invoke_from IS NULL OR invoke_from='web-app')
FOR UPDATE;

-- name: ClearGuestDefaults :exec
DELETE FROM app_connections
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND end_user_id=sqlc.arg(visitor)::text::uuid;

-- name: ClearGuestConversationChoices :exec
DELETE FROM session_connections
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND session_id=sqlc.arg(conversation)::text::uuid;

-- name: AddGuestDefault :exec
INSERT INTO app_connections (id,tenant_id,app_id,workflow_id,node_id,end_user_id,provider,connection_id)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(workflow)::text::uuid,
 sqlc.arg(node),sqlc.arg(visitor)::text::uuid,sqlc.arg(provider),sqlc.arg(connection)::text::uuid);

-- name: AddGuestConversationChoice :exec
INSERT INTO session_connections (id,tenant_id,app_id,workflow_id,node_id,session_id,provider,connection_id)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(workflow)::text::uuid,
 sqlc.arg(node),sqlc.arg(conversation)::text::uuid,sqlc.arg(provider),sqlc.arg(connection)::text::uuid);

-- name: RecordGuestToolUse :execrows
UPDATE end_user_connections
SET last_active_at=greatest(last_active_at,clock_timestamp() AT TIME ZONE 'UTC')
WHERE id=sqlc.arg(connection)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid
 AND account_id IS NULL AND end_user_id=sqlc.arg(visitor)::text::uuid
 AND revision=sqlc.arg(expected) AND status='connected';

-- name: InactiveGuestConnections :many
SELECT c.id::text AS id,c.tenant_id::text AS tenant,c.end_user_id::text AS visitor,
 u.app_id::text AS app,c.last_active_at
FROM end_user_connections c JOIN end_users u ON u.id=c.end_user_id AND u.tenant_id=c.tenant_id
WHERE c.account_id IS NULL AND u.type='browser' AND u.account_id IS NULL AND u.app_id IS NOT NULL
 AND c.last_active_at<sqlc.arg(cutoff)::timestamp
 AND (sqlc.arg(cursor_id)::text='' OR
     (c.last_active_at,c.id)>(sqlc.arg(activity)::timestamp,nullif(sqlc.arg(cursor_id)::text,'')::uuid))
ORDER BY c.last_active_at,c.id LIMIT sqlc.arg(batch)::int;

-- name: ExpireGuestConnection :one
WITH owner_ AS MATERIALIZED (
 SELECT id FROM end_users WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND id=sqlc.arg(visitor)::text::uuid AND type='browser' AND account_id IS NULL FOR SHARE SKIP LOCKED
), candidate AS (
 SELECT c.id FROM owner_ u JOIN end_user_connections c ON c.end_user_id=u.id
 WHERE c.id=sqlc.arg(connection)::text::uuid AND c.tenant_id=sqlc.arg(tenant)::text::uuid
 AND c.account_id IS NULL AND c.last_active_at<sqlc.arg(cutoff)::timestamp
 FOR UPDATE OF c SKIP LOCKED
)
DELETE FROM end_user_connections WHERE id IN (SELECT id FROM candidate)
RETURNING *;
