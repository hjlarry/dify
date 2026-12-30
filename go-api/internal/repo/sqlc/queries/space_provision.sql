-- name: CheckSpaceCreator :one
SELECT j.role FROM tenant_account_joins j JOIN accounts a ON a.id=j.account_id AND a.status='active'
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.account_id=sqlc.arg(actor)::text::uuid
FOR SHARE OF j,a;

-- name: PriorSpaceCreation :one
SELECT c.id::text AS control,c.owner_account_id::text AS owner,c.state,
 coalesce(o.command_payload,'{}'::json)::json AS payload
FROM knowledge_fs_control_spaces c
LEFT JOIN knowledge_fs_lifecycle_outbox o ON o.tenant_id=c.tenant_id AND o.control_space_id=c.id
 AND o.operation_id=sqlc.arg(command)::text::uuid AND o.idempotency_key=sqlc.arg(key)::text AND o.operation='provision'
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.provisioning_key=sqlc.arg(provision)::text
FOR SHARE OF c;

-- name: InsertProductSpace :exec
INSERT INTO knowledge_fs_control_spaces (tenant_id,id,owner_account_id,provisioning_key,lifecycle_operation_id,visibility)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,sqlc.arg(actor)::text::uuid,
 sqlc.arg(provision)::text,sqlc.arg(command)::text::uuid,sqlc.arg(visibility)::text);

-- name: InitializeSpaceGrants :exec
WITH seeded AS (
 INSERT INTO knowledge_fs_authorization_revisions (tenant_id,control_space_id)
 VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid)
 RETURNING tenant_id,control_space_id
)
INSERT INTO knowledge_fs_control_space_permissions(tenant_id,control_space_id,account_id,role,granted_by_account_id)
SELECT s.tenant_id,s.control_space_id,v.id::uuid,
 CASE WHEN v.id=sqlc.arg(actor)::text THEN 'owner' ELSE 'viewer' END,sqlc.arg(actor)::text::uuid
FROM seeded s CROSS JOIN unnest(sqlc.arg(accounts)::text[]) AS v(id);

-- name: QueueSpaceProvision :exec
INSERT INTO knowledge_fs_lifecycle_outbox(tenant_id,control_space_id,operation_id,operation,idempotency_key,
 command_payload,expected_control_space_version,expected_knowledge_space_revision)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,sqlc.arg(command)::text::uuid,'provision',
 sqlc.arg(key)::text,sqlc.arg(payload)::json,0,0);
