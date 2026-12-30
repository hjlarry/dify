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
