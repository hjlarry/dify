-- name: SetupState :one
SELECT (SELECT setup_at FROM dify_setups ORDER BY setup_at LIMIT 1)::timestamp AS setup_at,
       EXISTS(SELECT 1 FROM tenants) AS has_tenants;

-- name: LockSetup :exec
LOCK TABLE dify_setups IN EXCLUSIVE MODE;

-- name: CreateSetupAccount :exec
INSERT INTO accounts(id,name,email,normalized_email,password,password_salt,interface_language,
  interface_theme,timezone,status,initialized_at,first_workspace_created_at,last_login_ip)
VALUES(sqlc.arg(account)::text::uuid,sqlc.arg(name),sqlc.arg(email),sqlc.arg(normalized)::text,
  sqlc.arg(digest)::text,sqlc.arg(salt)::text,sqlc.arg(language)::text,'light',sqlc.arg(zone)::text,'active',now(),now(),sqlc.arg(ip)::text);

-- name: CreateSetupTenant :exec
INSERT INTO tenants(id,name,encrypt_public_key)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(name),sqlc.arg(public_key)::text);

-- name: LinkOwner :exec
INSERT INTO tenant_account_joins(tenant_id,account_id,role,current,last_opened_at)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(account)::text::uuid,'owner',true,now());

-- name: FinishSetup :exec
INSERT INTO dify_setups(version,instance_id,deployment_credential_key_ref)
VALUES('1.21.1',sqlc.arg(instance)::text,sqlc.arg(public_key)::text);

-- name: LoginCandidates :many
SELECT id::text,name,email,password,password_salt,status
FROM accounts WHERE email IN (sqlc.arg(email)::text, lower(sqlc.arg(email)::text))
ORDER BY (email=sqlc.arg(email)::text) DESC,id;

-- name: CompleteLogin :execrows
UPDATE accounts SET last_login_at=now(),last_login_ip=sqlc.arg(ip)::text,
 last_active_at=now(), updated_at=now(),
 status=CASE WHEN status='pending' OR sqlc.arg(initialize)::boolean THEN 'active' ELSE status END,
 initialized_at=CASE WHEN status='pending' OR (status='uninitialized' AND sqlc.arg(initialize)::boolean) THEN now() ELSE initialized_at END
WHERE id=sqlc.arg(account)::text::uuid AND email=sqlc.arg(email) AND status IN ('active','pending','uninitialized')
AND password=sqlc.arg(digest)::text AND password_salt=sqlc.arg(salt)::text;

-- name: AccountStatus :one
SELECT status FROM accounts WHERE id=sqlc.arg(account)::text::uuid;

-- name: LockAccount :one
SELECT status FROM accounts WHERE id=sqlc.arg(account)::text::uuid FOR UPDATE;

-- name: TouchAccount :exec
UPDATE accounts SET last_active_at=now()
WHERE id=sqlc.arg(account)::text::uuid AND last_active_at<now()-interval '10 minutes';

-- name: AccountProfile :one
SELECT a.id::text AS id, a.name, a.email, a.avatar, (a.password IS NOT NULL)::bool AS is_password_set,
       a.interface_language, a.interface_theme, a.timezone, a.last_login_at, a.last_login_ip,
       a.created_at, a.first_workspace_created_at,
       EXISTS(SELECT 1 FROM tenant_account_joins j JOIN tenants t ON t.id=j.tenant_id WHERE j.account_id=a.id AND j.role='owner') AS has_owned_tenant,
       EXISTS(SELECT 1 FROM tenant_account_joins j JOIN tenants t ON t.id=j.tenant_id WHERE j.account_id=a.id) AS has_tenant
FROM accounts a WHERE id=sqlc.arg(account)::text::uuid AND status='active';

-- name: UpdateProfile :execrows
UPDATE accounts SET name=coalesce(sqlc.narg(name)::text,name),
       avatar=coalesce(sqlc.narg(avatar)::text,avatar),
       interface_language=coalesce(sqlc.narg(language)::text,interface_language),
       interface_theme=coalesce(sqlc.narg(theme)::text,interface_theme),
       timezone=coalesce(sqlc.narg(zone)::text,timezone),updated_at=now()
WHERE id=sqlc.arg(account)::text::uuid AND status='active';

-- name: ActiveWorkspace :one
SELECT j.tenant_id::text AS tenant_id, t.name,j.role,j.current,t.status,t.created_at,j.last_opened_at,t.custom_config
FROM tenant_account_joins j JOIN tenants t ON t.id=j.tenant_id
WHERE j.account_id=sqlc.arg(account)::text::uuid AND t.status='normal'
AND (sqlc.arg(requested)::text='' OR t.id=nullif(sqlc.arg(requested)::text,'')::uuid)
ORDER BY j.current DESC,j.id LIMIT 1;

-- name: ListWorkspaces :many
SELECT j.tenant_id::text AS tenant_id, t.name,j.role,j.current,t.status,t.created_at,j.last_opened_at,t.custom_config
FROM tenant_account_joins j JOIN tenants t ON t.id=j.tenant_id
WHERE j.account_id=sqlc.arg(account)::text::uuid AND t.status='normal'
ORDER BY t.created_at ASC,j.id;

-- name: SetCurrentWorkspace :execrows
UPDATE tenant_account_joins j SET current=(j.tenant_id=sqlc.arg(tenant)::text::uuid),
       updated_at=now(), last_opened_at=CASE WHEN j.tenant_id=sqlc.arg(tenant)::text::uuid THEN now() ELSE last_opened_at END
WHERE j.account_id=sqlc.arg(account)::text::uuid AND (j.current OR j.tenant_id=sqlc.arg(tenant)::text::uuid);


-- name: InvitationDetails :one
SELECT a.status,t.name,
  EXISTS(SELECT 1 FROM tenant_account_joins j WHERE j.tenant_id=t.id AND j.account_id=a.id) AS joined
FROM accounts a CROSS JOIN tenants t
WHERE a.id=sqlc.arg(account)::text::uuid AND a.email=sqlc.arg(email)
  AND a.status IN ('pending','uninitialized','active')
  AND t.id=sqlc.arg(tenant)::text::uuid AND t.status='normal';

-- name: SetInvitePassword :execrows
UPDATE accounts SET password=sqlc.arg(digest)::text,password_salt=sqlc.arg(salt)::text,updated_at=now()
WHERE id=sqlc.arg(account)::text::uuid AND email=sqlc.arg(email) AND password IS NULL
AND status IN ('active','pending','uninitialized');

-- name: LockInvitedWorkspace :one
SELECT id::text FROM tenants WHERE id=sqlc.arg(tenant)::text::uuid AND status='normal' FOR UPDATE;

-- name: CountMembers :one
SELECT count(*)::bigint FROM tenant_account_joins WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: AcceptMembership :exec
INSERT INTO tenant_account_joins(tenant_id,account_id,role)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(account)::text::uuid,sqlc.arg(role))
ON CONFLICT (tenant_id,account_id) DO NOTHING;

-- name: ActivateAccount :execrows
UPDATE accounts SET status='active', initialized_at=coalesce(initialized_at,now()),
  name=coalesce(sqlc.narg(name)::text,name),interface_language=coalesce(sqlc.narg(language)::text,interface_language),
  timezone=coalesce(sqlc.narg(zone)::text,timezone),updated_at=now()
WHERE id=sqlc.arg(account)::text::uuid AND email=sqlc.arg(email) AND status IN ('active','pending','uninitialized');

-- name: InitializeAccount :execrows
UPDATE accounts SET status='active',interface_theme='light',initialized_at=now(),updated_at=now(),
    interface_language=sqlc.arg(language)::text, timezone=sqlc.arg(zone)::text
WHERE id=sqlc.arg(account)::text::uuid AND status='uninitialized';

-- name: Credentials :one
SELECT coalesce(password,'')::text AS digest,coalesce(password_salt,'')::text AS salt
FROM accounts WHERE id=sqlc.arg(account)::text::uuid AND status='active';

-- name: ChangePassword :execrows
UPDATE accounts SET password=sqlc.arg(digest)::text,password_salt=sqlc.arg(salt)::text, updated_at=now()
WHERE id=sqlc.arg(account)::text::uuid AND status='active'
AND coalesce(password,'')=sqlc.arg(previous)::text;

-- name: AccountAvatar :one
-- Avatars are account-scoped, including when the uploader later switches
-- workspaces. Lock the file through profile changes to serialize cleanup.
SELECT f.tenant_id::text AS tenant, a.avatar, lower(f.extension)::text AS extension,
       lower(coalesce(f.mime_type,''))::text AS media
FROM upload_files f JOIN accounts a ON a.id=f.created_by
WHERE f.created_by_role='account' AND f.id=sqlc.arg(file_id)::text::uuid
  AND a.id=sqlc.arg(account)::text::uuid
FOR SHARE OF f;

-- name: ConsumeInvitationCode :execrows
UPDATE invitation_codes SET status='used',used_at=now(),
 used_by_account_id=sqlc.arg(account)::text::uuid,used_by_tenant_id=sqlc.arg(tenant)::text::uuid
WHERE id=(SELECT c.id FROM invitation_codes c WHERE c.code=sqlc.arg(code) AND c.status='unused' ORDER BY c.id LIMIT 1)
AND status='unused';

-- name: AccountDeletionMemberships :many
SELECT tenant_id::text AS tenant_id FROM tenant_account_joins
WHERE account_id=sqlc.arg(account)::text::uuid
ORDER BY tenant_id;
