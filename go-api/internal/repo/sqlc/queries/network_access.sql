-- name: NetworkAccessApps :many
SELECT a.id::text AS id, a.name, a.mode, a.icon, a.icon_type, a.icon_background,
       coalesce((SELECT g.id::text FROM agents g
                 WHERE g.tenant_id = a.tenant_id AND g.scope = 'roster' AND g.status = 'active'
                   AND g.source IN ('agent_app','imported') AND g.app_id = a.id
                 ORDER BY g.id LIMIT 1), '')::text AS bound_agent_id
FROM apps a
WHERE a.tenant_id = sqlc.arg(tenant)::text::uuid AND a.status = 'normal'
  AND a.id = ANY(sqlc.arg(ids)::text[]::uuid[])
  AND NOT EXISTS (SELECT 1 FROM agents hidden
                  WHERE hidden.tenant_id = a.tenant_id AND hidden.scope = 'workflow_only' AND hidden.backing_app_id = a.id);
