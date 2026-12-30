-- name: EnterpriseApps :many
-- The page is selected before the per-app publication and usage checks.
-- Never include private Agent backing apps or archived roster entries.
WITH page AS (
 SELECT a.id,a.tenant_id,a.mode,a.name,a.description,a.icon_type,a.icon,a.icon_background,
  a.created_at,a.updated_at,a.created_by,a.workflow_id,a.enable_site,a.enable_api,
  count(*) OVER () AS total,
  row_number() OVER (ORDER BY
   CASE WHEN sqlc.arg(ordering)::text='name.asc' THEN lower(a.name) END,
   CASE WHEN sqlc.arg(ordering)::text='name.desc' THEN lower(a.name) END DESC,
   CASE WHEN sqlc.arg(ordering)::text='created_at.asc' THEN a.created_at END,
   CASE WHEN sqlc.arg(ordering)::text='created_at.desc' THEN a.created_at END DESC,a.id) AS ordinal
 FROM apps a
 WHERE NOT a.is_universal AND a.status='normal'
 AND (a.mode IN ('workflow','advanced-chat','chat','agent-chat') OR (a.mode='agent' AND EXISTS (
  SELECT 1 FROM agents g WHERE g.app_id=a.id AND g.tenant_id=a.tenant_id
   AND g.scope='roster' AND g.source IN ('agent_app','imported') AND g.status='active')))
 AND (sqlc.arg(app)::text='' OR a.id=nullif(sqlc.arg(app)::text,'')::uuid)
 AND (coalesce(cardinality(sqlc.arg(workspaces)::text[]),0)=0 OR a.tenant_id=ANY(sqlc.arg(workspaces)::text[]::uuid[]))
 AND (coalesce(cardinality(sqlc.arg(modes)::text[]),0)=0 OR a.mode=ANY(sqlc.arg(modes)::text[]))
 AND (sqlc.arg(search)::text='' OR strpos(lower(a.name),lower(sqlc.arg(search)::text))>0)
 ORDER BY ordinal
 LIMIT sqlc.arg(page_limit)::integer OFFSET sqlc.arg(page_offset)::integer
)
SELECT p.total::bigint AS total,p.id::text AS id,p.tenant_id::text AS tenant,p.name,p.description,p.mode,
 p.icon_type,p.icon,p.icon_background,p.created_at,p.updated_at,p.enable_site,p.enable_api,
 t.name AS workspace_name,c.id AS creator,c.name AS creator_name,c.email AS creator_email,
 coalesce(w.id::text,v.id::text,'')::text AS published_id,
 coalesce(g.id::text,'')::text AS agent_id,
 calls.invocations::bigint AS invocations,calls.failed::bigint AS failed,
 CASE WHEN sqlc.arg(app)::text<>'' THEN
  CASE WHEN p.mode IN ('workflow','advanced-chat') THEN (
    SELECT r.created_at FROM workflow_runs r WHERE r.app_id=p.id AND r.tenant_id=p.tenant_id
    AND r.triggered_from IN ('app-run','webhook','schedule','plugin') ORDER BY r.created_at DESC LIMIT 1)
  ELSE (SELECT m.created_at FROM messages m WHERE m.app_id=p.id AND m.invoke_from<>'debugger' ORDER BY m.created_at DESC LIMIT 1)
  END END::timestamp AS last_invoked_at
FROM page p
LEFT JOIN tenants t ON t.id=p.tenant_id
LEFT JOIN accounts c ON c.id=p.created_by
LEFT JOIN workflows w ON p.mode IN ('workflow','advanced-chat') AND w.tenant_id=p.tenant_id AND w.id=p.workflow_id AND w.app_id=p.id
LEFT JOIN agents g ON p.mode='agent' AND g.id=(
 SELECT roster.id FROM agents roster WHERE roster.tenant_id=p.tenant_id AND roster.app_id=p.id
 AND roster.scope='roster' AND roster.status='active' AND roster.source IN ('agent_app','imported')
 ORDER BY roster.id LIMIT 1)
LEFT JOIN agent_config_snapshots v ON v.id=g.active_config_snapshot_id AND v.tenant_id=g.tenant_id AND v.agent_id=g.id
 AND EXISTS (SELECT 1 FROM agent_config_revisions rev WHERE rev.tenant_id=g.tenant_id AND rev.agent_id=g.id
  AND rev.current_snapshot_id=v.id
  AND rev.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version'))
CROSS JOIN LATERAL (
 SELECT count(*) AS invocations,count(*) FILTER (WHERE recent.failure) AS failed FROM (
  SELECT r.status IN ('failed','partial-succeeded') AS failure FROM workflow_runs r
  WHERE p.mode IN ('workflow','advanced-chat') AND r.app_id=p.id AND r.tenant_id=p.tenant_id
   AND r.triggered_from IN ('app-run','webhook','schedule','plugin') AND r.created_at>=sqlc.arg(since)::timestamp
  UNION ALL
  SELECT m.status='error' AS failure FROM messages m
  WHERE p.mode NOT IN ('workflow','advanced-chat') AND m.app_id=p.id AND m.invoke_from<>'debugger'
   AND m.created_at>=sqlc.arg(since)::timestamp
 ) recent
) calls
ORDER BY p.ordinal;
