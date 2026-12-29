-- name: LookupTriggerEndpoint :many
SELECT id::text,tenant_id::text AS tenant,provider_id,endpoint_id,credential_type,credentials::text,
 parameters::text,properties::text,expires_at,credential_expires_at,user_id::text AS owner
FROM trigger_subscriptions
WHERE endpoint_id=sqlc.arg(endpoint)::text LIMIT 2;

-- name: AcceptTriggerCallback :execrows
INSERT INTO go_trigger_callbacks(id,tenant_id,subscription_id,endpoint_id,provider_id,identifier,session_id,request_bytes,payload)
SELECT sqlc.arg(callback)::text::uuid,s.tenant_id,s.id,s.endpoint_id,s.provider_id,sqlc.arg(identifier)::text,
 sqlc.arg(actor_session)::text,sqlc.arg(raw)::bytea,sqlc.arg(payload)::bytea
FROM trigger_subscriptions s
WHERE s.id=sqlc.arg(subscription)::text::uuid AND s.tenant_id=sqlc.arg(tenant)::text::uuid
 AND s.endpoint_id=sqlc.arg(endpoint)::text AND s.provider_id=sqlc.arg(provider)::text
FOR SHARE;

-- name: EnqueueTriggerEvent :execrows
INSERT INTO go_trigger_deliveries(callback_id,app_id,workflow_id,node_id,event_name)
SELECT c.id,a.id,w.id,p.node_id,p.event_name
FROM go_trigger_callbacks c
JOIN workflow_plugin_triggers p ON p.tenant_id=c.tenant_id AND p.provider_id=c.provider_id
 AND p.subscription_id=c.subscription_id::text AND p.event_name=sqlc.arg(event)::text
JOIN apps a ON a.id=p.app_id AND a.tenant_id=p.tenant_id AND a.status='normal' AND a.mode='workflow'
JOIN workflows w ON w.id=a.workflow_id AND w.app_id=a.id AND w.tenant_id=a.tenant_id AND w.version<>'draft'
WHERE c.id=sqlc.arg(callback)::text::uuid AND c.tenant_id=sqlc.arg(tenant)::text::uuid
AND EXISTS(SELECT 1 FROM app_triggers t WHERE t.tenant_id=a.tenant_id AND t.app_id=a.id AND t.node_id=p.node_id
 AND t.trigger_type='trigger-plugin' AND t.status='enabled');

-- name: TriggerCallback :one
SELECT c.tenant_id::text AS tenant,c.subscription_id::text AS subscription,c.endpoint_id,c.provider_id,c.identifier,
 c.session_id,c.request_bytes,c.payload
FROM go_trigger_callbacks c
JOIN trigger_subscriptions s ON s.id=c.subscription_id AND s.tenant_id=c.tenant_id
 AND s.endpoint_id=c.endpoint_id AND s.provider_id=c.provider_id
WHERE c.id=sqlc.arg(callback)::text::uuid AND c.tenant_id=sqlc.arg(tenant)::text::uuid
AND (NOT sqlc.arg(debug)::boolean OR c.expires_at>now());

-- name: ClaimTriggerDelivery :one
WITH candidate AS (
 SELECT d.id FROM go_trigger_deliveries d
 WHERE d.state<>'admitting' AND d.available_at<=now()
 ORDER BY d.available_at,d.id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE go_trigger_deliveries d SET state=CASE WHEN d.state='invoking' THEN d.state ELSE 'claimed' END,
 lease=sqlc.arg(lease)::text::uuid,available_at=now()+sqlc.arg(seconds)::integer*interval '1 second'
FROM candidate k,go_trigger_callbacks c
WHERE d.id=k.id AND d.callback_id=c.id
RETURNING d.id::text AS delivery,d.callback_id::text AS callback,c.tenant_id::text AS tenant,c.session_id,c.endpoint_id,c.provider_id,
 d.app_id::text AS app,d.workflow_id::text AS workflow,d.node_id,d.event_name,d.state,d.reservation;

-- name: PluginTriggerGraph :one
SELECT w.graph FROM go_trigger_deliveries d
JOIN go_trigger_callbacks c ON c.id=d.callback_id
JOIN apps a ON a.id=d.app_id AND a.tenant_id=c.tenant_id AND a.status='normal' AND a.mode='workflow'
JOIN workflows w ON w.id=d.workflow_id AND a.workflow_id=w.id AND w.app_id=a.id AND w.tenant_id=a.tenant_id AND w.version<>'draft'
JOIN workflow_plugin_triggers p ON p.tenant_id=c.tenant_id AND p.app_id=a.id AND p.node_id=d.node_id
 AND p.subscription_id=c.subscription_id::text AND p.provider_id=c.provider_id AND p.event_name=d.event_name
WHERE d.id=sqlc.arg(delivery)::text::uuid AND d.lease=sqlc.arg(lease)::text::uuid AND d.state='claimed'
AND EXISTS(SELECT 1 FROM app_triggers t WHERE t.tenant_id=c.tenant_id AND t.app_id=d.app_id AND t.node_id=d.node_id
 AND t.trigger_type='trigger-plugin' AND t.status='enabled');

-- name: StartTriggerInvocation :execrows
UPDATE go_trigger_deliveries d SET state='invoking',reservation=sqlc.arg(reservation)::text,
 available_at=now()+sqlc.arg(seconds)::integer*interval '1 second'
FROM go_trigger_callbacks c,trigger_subscriptions s
WHERE d.id=sqlc.arg(delivery)::text::uuid AND d.lease=sqlc.arg(lease)::text::uuid AND d.state='claimed'
AND c.id=d.callback_id AND c.tenant_id=sqlc.arg(tenant)::text::uuid AND s.id=c.subscription_id
AND s.endpoint_id=c.endpoint_id AND s.provider_id=c.provider_id AND s.tenant_id=c.tenant_id;

-- name: AdmitTriggerInvocation :execrows
UPDATE go_trigger_deliveries SET state='admitting'
WHERE id=sqlc.arg(delivery)::text::uuid AND lease=sqlc.arg(lease)::text::uuid AND state='invoking';

-- name: RemoveTriggerDelivery :execrows
DELETE FROM go_trigger_deliveries WHERE id=sqlc.arg(delivery)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND state<>'admitting';

-- name: TrimTriggerDeliveries :exec
DELETE FROM go_trigger_deliveries d USING workflow_trigger_logs l
WHERE d.state='admitting' AND d.id=l.id AND l.status<>'pending';

-- name: TrimTriggerCallbacks :exec
DELETE FROM go_trigger_callbacks c WHERE c.expires_at<=now()
AND NOT EXISTS(SELECT 1 FROM go_trigger_deliveries d WHERE d.callback_id=c.id);

-- name: PendingTriggerRefund :exec
INSERT INTO go_trigger_refunds(delivery_id,tenant_id,app_id,reservation)
VALUES(sqlc.arg(delivery)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(reservation)::text)
ON CONFLICT (delivery_id) DO NOTHING;

-- name: ClaimTriggerRefund :one
WITH candidate AS (
 SELECT delivery_id FROM go_trigger_refunds WHERE available_at<=now()
 ORDER BY available_at,delivery_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE go_trigger_refunds r SET available_at=now()+interval '1 minute' FROM candidate c
WHERE c.delivery_id=r.delivery_id
RETURNING r.delivery_id::text AS delivery,r.tenant_id::text AS tenant,r.app_id::text AS app,r.reservation;

-- name: SettleTriggerRefund :exec
DELETE FROM go_trigger_refunds WHERE delivery_id=sqlc.arg(delivery)::text::uuid
 AND tenant_id=sqlc.arg(tenant)::text::uuid AND reservation=sqlc.arg(reservation)::text;

-- name: FailedPluginExecution :execrows
WITH failed AS (
 INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,graph,inputs,status,outputs,error,
     elapsed_time,total_tokens,total_steps,created_by_role,created_by,created_at,finished_at,exceptions_count)
 SELECT sqlc.arg(run_id)::text::uuid,w.tenant_id,w.app_id,w.id,w.type,'plugin',w.version,w.graph,
    jsonb_build_object('event_name',sqlc.arg(event_name)::text,'subscription_id',c.subscription_id,
                       'request_id',c.id,'plugin_trigger_id',p.id)::text,
    'failed','{}',l.error,0,0,0,l.created_by_role,l.created_by::uuid,now(),now(),0
 FROM workflow_trigger_logs l
 JOIN workflows w ON w.tenant_id=l.tenant_id AND w.app_id=l.app_id AND w.id=l.workflow_id AND w.version<>'draft'
 JOIN go_trigger_callbacks c ON c.id=sqlc.arg(callback)::text::uuid AND c.tenant_id=l.tenant_id
 JOIN end_users u ON u.id=l.created_by::uuid AND u.app_id=w.app_id AND u.tenant_id=w.tenant_id
 LEFT JOIN workflow_plugin_triggers p ON p.app_id=w.app_id AND p.tenant_id=w.tenant_id AND p.node_id=l.root_node_id
   AND p.subscription_id=c.subscription_id::text AND p.provider_id=c.provider_id AND p.event_name=sqlc.arg(event_name)::text
 WHERE l.id=sqlc.arg(delivery)::text::uuid AND l.tenant_id=sqlc.arg(tenant)::text::uuid AND l.app_id=sqlc.arg(app)::text::uuid
 AND l.trigger_type='trigger-plugin' AND l.created_by_role='end_user' AND l.status='failed' AND l.workflow_run_id IS NULL
 RETURNING id,tenant_id,app_id
)
UPDATE workflow_trigger_logs l SET workflow_run_id=f.id,elapsed_time=0,total_tokens=0
FROM failed f WHERE l.id=sqlc.arg(delivery)::text::uuid AND l.tenant_id=f.tenant_id AND l.app_id=f.app_id;
