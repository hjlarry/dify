-- name: LockNormalizedEmail :exec
-- Upgraded databases may have duplicate legacy rows and no unique index.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(normalized)::text, 42));

-- name: CreateRegisteredAccount :execrows
INSERT INTO accounts(id,name,email,normalized_email,password,password_salt,
    interface_language,interface_theme,timezone,status,last_login_ip,last_login_at,initialized_at)
SELECT sqlc.arg(account)::text::uuid,sqlc.arg(name)::text,sqlc.arg(email)::text,sqlc.arg(normalized)::text,
    nullif(sqlc.arg(digest)::text,''),nullif(sqlc.arg(salt)::text,''),
    sqlc.arg(language)::text,'light',sqlc.arg(zone)::text,sqlc.arg(status)::text,nullif(sqlc.arg(ip)::text,''),
    CASE WHEN sqlc.arg(ip)::text<>'' THEN now() END,
    CASE WHEN sqlc.arg(initialized)::boolean THEN now() END
WHERE NOT EXISTS (SELECT 1 FROM accounts WHERE normalized_email=sqlc.arg(normalized)::text
    OR (normalized_email IS NULL AND lower(email)=lower(sqlc.arg(email)::text)))
ON CONFLICT DO NOTHING;

-- name: CreateOwnerMembership :exec
INSERT INTO tenant_account_joins(tenant_id,account_id,role)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(account)::text::uuid,'owner');

-- name: MarkFirstWorkspace :exec
UPDATE accounts AS a SET first_workspace_created_at=coalesce(a.first_workspace_created_at,t.created_at),
  initialized_at=CASE WHEN a.status='uninitialized' THEN t.created_at ELSE a.initialized_at END,
  status=CASE WHEN a.status='uninitialized' THEN 'active' ELSE a.status END,
  updated_at=now()
FROM tenants AS t WHERE a.id=sqlc.arg(account)::text::uuid AND t.id=sqlc.arg(tenant)::text::uuid;

-- name: CreateWorkspaceUpgradeDefaults :exec
INSERT INTO tenant_plugin_auto_upgrade_strategies
    (tenant_id,category,strategy_setting,upgrade_time_of_day,upgrade_mode,exclude_plugins,include_plugins)
SELECT sqlc.arg(tenant)::text::uuid,category,
       CASE WHEN category='model' THEN 'latest' ELSE 'fix_only' END,
       sqlc.arg(upgrade_time)::integer,'exclude','[]'::json,'[]'::json
FROM (VALUES ('tool'),('model'),('extension'),('agent-strategy'),('datasource'),('trigger')) AS categories(category);

-- name: WorkspaceActivation :one
SELECT j.tenant_id::text AS workspace_id,a.first_workspace_created_at
FROM accounts a
JOIN tenant_account_joins j ON j.account_id=a.id
JOIN tenants t ON t.id=j.tenant_id AND t.status='normal'
WHERE a.id=sqlc.arg(account)::text::uuid
ORDER BY j.current DESC,j.id LIMIT 1;

-- name: ActivateJoinedAccount :exec
UPDATE accounts SET status='active',initialized_at=now(),updated_at=now()
WHERE id=sqlc.arg(account)::text::uuid AND status='uninitialized';

-- name: LockActivationAccount :one
SELECT email,status FROM accounts WHERE id=sqlc.arg(account)::text::uuid FOR UPDATE;

-- name: CompleteCodeLogin :execrows
UPDATE accounts SET last_login_at=now(),last_login_ip=sqlc.arg(ip)::text,updated_at=now(),
   initialized_at=CASE WHEN status='uninitialized' AND sqlc.arg(initialize)::boolean THEN now() ELSE initialized_at END,
   status=CASE WHEN status='pending' OR sqlc.arg(initialize)::boolean THEN 'active' ELSE status END
WHERE id=sqlc.arg(account)::text::uuid AND email=sqlc.arg(email)
  AND status IN ('active','pending','uninitialized');

-- name: ProvisioningOwner :one
-- Preserve the exact first legacy match, even before email normalization.
SELECT id::text FROM accounts WHERE email=sqlc.arg(email)::text LIMIT 1;

-- name: ReserveWorkspace :execrows
-- Claim a caller-selected tenant ID before creating the private key.
INSERT INTO tenants(id,name)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(name)::text) ON CONFLICT(id) DO NOTHING;

-- name: BindWorkspacePublicKey :one
UPDATE tenants SET encrypt_public_key=sqlc.arg(public_key)::text
WHERE id=sqlc.arg(tenant)::text::uuid AND encrypt_public_key IS NULL
RETURNING plan,status,created_at,updated_at;
