-- name: WebPublication :one
-- A code may occur more than once on upgraded installations. A passport
-- always supplies both the app id and code, and cannot drift to another app.
SELECT s.id::text AS site,s.code::text AS code,s.show_workflow_steps,
 a.id::text AS app,a.tenant_id::text AS tenant,a.name,a.mode,
 coalesce(a.workflow_id::text,'')::text AS workflow,coalesce(a.app_model_config_id::text,'')::text AS model_config,
 coalesce(e.id::text,'')::text AS visitor,coalesce(e.session_id,'')::text AS session_id,(e.account_id IS NOT NULL)::boolean AS linked
FROM sites s JOIN apps a ON a.id=s.app_id
LEFT JOIN end_users e ON e.id=nullif(sqlc.arg(visitor)::text,'')::uuid AND e.tenant_id=a.tenant_id AND e.app_id=a.id
WHERE a.status='normal' AND s.status='normal' AND a.enable_site
 AND (s.code=sqlc.arg(code)::text OR sqlc.arg(code)::text='')
 AND (a.id=nullif(sqlc.arg(app)::text,'')::uuid OR sqlc.arg(app)::text='')
 AND (sqlc.arg(code)::text<>'' OR sqlc.arg(app)::text<>'') AND coalesce(s.code,'')<>''
 AND (
   (a.mode IN ('workflow','advanced-chat') AND EXISTS(
      SELECT 1 FROM workflows w WHERE w.id=a.workflow_id AND w.app_id=a.id AND w.tenant_id=a.tenant_id AND w.version<>'draft'))
   OR (a.mode IN ('chat','agent-chat') AND EXISTS(
      SELECT 1 FROM app_model_configs c WHERE c.id=a.app_model_config_id AND c.app_id=a.id))
   OR (a.mode='agent' AND EXISTS(
      SELECT 1 FROM agents g JOIN agent_config_snapshots c ON c.id=g.active_config_snapshot_id AND c.agent_id=g.id AND c.tenant_id=g.tenant_id
      JOIN agent_config_revisions r ON r.tenant_id=g.tenant_id AND r.agent_id=g.id AND r.current_snapshot_id=c.id
      WHERE g.tenant_id=a.tenant_id AND g.app_id=a.id AND g.scope='roster' AND g.source IN ('agent_app','imported')
       AND g.status='active' AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))
 )
ORDER BY s.created_at,s.id LIMIT 1;

-- name: LockWebSite :one
SELECT s.id::text FROM sites s JOIN apps a ON a.id=s.app_id
WHERE s.id=sqlc.arg(site)::text::uuid AND s.code=sqlc.arg(code)::text AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.id=sqlc.arg(app)::text::uuid AND s.status='normal' AND a.status='normal' AND a.enable_site
FOR SHARE OF s,a;

-- name: WebSessionUsed :one
SELECT EXISTS(SELECT 1 FROM end_users WHERE session_id=sqlc.arg(session)::text);

-- name: CreateWebVisitor :one
INSERT INTO end_users(tenant_id,app_id,type,is_anonymous,session_id)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,'browser',true,sqlc.arg(session)::text)
RETURNING id::text;
