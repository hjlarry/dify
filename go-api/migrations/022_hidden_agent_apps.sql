-- Follow the roster rule from models.app_console_visibility and retain the
-- existing guard against workflow-only references even for a stale app mode.
-- Archived agents keep their execution apps private. A roster agent's
-- own public app stays visible even when it doubles as its backing app.
CREATE VIEW public.go_hidden_agent_apps AS
SELECT a.tenant_id,a.id AS app_id
FROM public.apps a
WHERE EXISTS (
 SELECT 1 FROM public.agents g
 WHERE g.tenant_id=a.tenant_id AND g.backing_app_id=a.id
 AND (g.scope='workflow_only' OR (a.mode='agent' AND g.scope='roster' AND g.app_id IS DISTINCT FROM a.id))
);
