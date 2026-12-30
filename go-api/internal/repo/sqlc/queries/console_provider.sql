-- name: ProviderApplications :many
SELECT app_icon, app_label, client_id, client_secret, redirect_uris, scope, auto_authorize
FROM oauth_provider_apps WHERE client_id=sqlc.arg(client_id)::text LIMIT 2;

-- name: OAuthProviderAccount :one
SELECT id::text AS id, name,email,avatar,interface_language,timezone,status,created_at
FROM accounts WHERE id=sqlc.arg(account_id)::text::uuid;
