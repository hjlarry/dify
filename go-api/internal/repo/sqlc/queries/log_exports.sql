-- name: ExportTarget :one
SELECT a.id::text AS id,a.name,a.mode,
 CASE WHEN sqlc.arg(kind)::text='agent' THEN
  coalesce((SELECT g.name FROM agents g WHERE g.tenant_id=a.tenant_id AND g.id=sqlc.arg(target)::text::uuid),'')
 ELSE a.name END::text AS mail_name
FROM apps a
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal' AND (
 (a.id=sqlc.arg(target)::text::uuid AND (
  (sqlc.arg(kind)::text='workflow' AND a.mode='workflow')
  OR (sqlc.arg(kind)::text='conversation' AND a.mode IN ('chat','agent-chat','advanced-chat'))))
 OR (sqlc.arg(kind)::text='agent' AND a.mode='agent' AND EXISTS(
  SELECT FROM agents g
  WHERE g.id=sqlc.arg(target)::text::uuid AND g.tenant_id=a.tenant_id AND g.status='active'
   AND ((g.scope='roster' AND g.source IN ('agent_app','imported')) OR (g.scope='workflow_only' AND g.source IN ('workflow','imported') AND g.workflow_id IS NOT NULL AND g.workflow_node_id IS NOT NULL))
   AND coalesce(g.backing_app_id,CASE WHEN g.scope='roster' THEN g.app_id END)=a.id)));
