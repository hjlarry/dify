-- name: ReadApps :many
WITH page AS (
    SELECT a.*,count(*) OVER () AS total,(star.id IS NOT NULL) AS is_starred
    FROM apps a
    LEFT JOIN app_stars star ON star.tenant_id=a.tenant_id AND star.app_id=a.id AND star.account_id=nullif(sqlc.arg(account)::text,'')::uuid
    WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND NOT a.is_universal
      AND (coalesce(cardinality(sqlc.arg(selected_apps)::text[]),0)=0 OR a.id::text=ANY(sqlc.arg(selected_apps)::text[]))
      AND (sqlc.arg(app)::text='' OR a.id=nullif(sqlc.arg(app)::text,'')::uuid)
      AND (a.mode=sqlc.arg(mode)::text OR (sqlc.arg(mode)::text='all' AND a.mode IN ('chat','agent-chat','workflow','advanced-chat','completion')))
      AND (a.mode<>'agent' OR EXISTS (SELECT 1 FROM agents g WHERE g.tenant_id=a.tenant_id AND g.status='active'
          AND ((sqlc.arg(agent_id)::text='' AND g.scope='roster' AND g.app_id=a.id
               AND NOT EXISTS (SELECT 1 FROM go_hidden_agent_apps h WHERE h.tenant_id=a.tenant_id AND h.app_id=a.id))
            OR (g.id=nullif(sqlc.arg(agent_id)::text,'')::uuid AND coalesce(g.backing_app_id,g.app_id)=a.id))))
      AND (sqlc.arg(unrestricted)::boolean OR a.maintainer=nullif(sqlc.arg(account)::text,'')::uuid OR a.id::text=ANY(sqlc.arg(permitted)::text[]))
      AND (NOT sqlc.arg(only_mine)::boolean OR a.created_by=nullif(sqlc.arg(account)::text,'')::uuid)
      AND (NOT sqlc.arg(starred)::boolean OR star.id IS NOT NULL)
      AND (NOT sqlc.arg(api_enabled)::boolean OR a.enable_api)
      AND (sqlc.narg(published)::boolean IS NULL OR (a.mode IN ('advanced-chat','workflow') AND
          sqlc.narg(published)::boolean=EXISTS (SELECT 1 FROM workflows w WHERE w.id=a.workflow_id AND w.tenant_id=a.tenant_id AND w.app_id=a.id)))
      AND (sqlc.arg(search)::text='' OR strpos(lower(a.name),lower(left(sqlc.arg(search)::text,30)))>0)
      AND (coalesce(cardinality(sqlc.arg(creators)::text[]),0)=0 OR a.created_by::text=ANY(sqlc.arg(creators)::text[]))
      AND NOT EXISTS (
          SELECT 1 FROM unnest(sqlc.arg(tags)::text[]) AS selected(tag) WHERE NOT EXISTS (
              SELECT 1 FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id AND t.type='app'
              WHERE b.tenant_id=a.tenant_id AND b.target_id=a.id AND b.tag_id::text=selected.tag))
    ORDER BY CASE WHEN sqlc.arg(sort_by)::text='earliest_created' THEN a.created_at END,
        CASE WHEN sqlc.arg(sort_by)::text='recently_created' THEN a.created_at END DESC,
        a.updated_at DESC, a.id DESC
    LIMIT sqlc.arg(page_limit)::integer OFFSET sqlc.arg(page_offset)::integer
)
SELECT p.total::bigint AS total,p.id::text AS id,p.name,p.description,p.mode,p.icon_type,p.icon,p.icon_background,p.is_starred::boolean AS is_starred,
       p.enable_api,p.enable_site,p.max_active_requests,p.use_icon_as_answer_icon,p.tracing,
       p.created_by,p.created_at,p.updated_by,p.updated_at,p.maintainer,u.name AS author,
       (SELECT g.id FROM agents g WHERE g.tenant_id=p.tenant_id AND g.status='active'
         AND ((sqlc.arg(agent_id)::text='' AND g.scope='roster' AND g.app_id=p.id)
           OR (g.id=nullif(sqlc.arg(agent_id)::text,'')::uuid AND coalesce(g.backing_app_id,g.app_id)=p.id))
         ORDER BY g.id LIMIT 1) AS bound_agent_id,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('id',t.id,'name',t.name,'type',t.type) ORDER BY t.created_at,t.id),'[]') FROM tags t
         JOIN tag_bindings b ON t.id=b.tag_id AND t.tenant_id=b.tenant_id
         WHERE b.tenant_id=p.tenant_id AND ((sqlc.arg(agent_id)::text='' AND b.target_id=p.id AND t.type='app')
           OR (b.target_id=nullif(sqlc.arg(agent_id)::text,'')::uuid AND t.type='agent')))::jsonb AS tags,
       (SELECT jsonb_build_object('id',w.id,'type',w.type,'kind',w.kind,'created_by',w.created_by,'updated_by',w.updated_by,
          'created_at',floor(extract(epoch from w.created_at)),'updated_at',floor(extract(epoch from w.updated_at)))
        FROM workflows w WHERE w.id=p.workflow_id AND w.tenant_id=p.tenant_id AND w.app_id=p.id)::jsonb AS workflow,
       (SELECT jsonb_build_object('type',d.type,'kind',d.kind,'triggers',d.graph::jsonb @? '$.nodes[*].data.type ? (@ like_regex "^trigger-")')
        FROM workflows d WHERE d.tenant_id=p.tenant_id AND d.app_id=p.id AND d.version='draft' ORDER BY d.updated_at DESC LIMIT 1)::jsonb AS draft,
       (SELECT to_jsonb(m) FROM app_model_configs m WHERE m.id=p.app_model_config_id AND m.app_id=p.id)::jsonb AS model_config,
       (SELECT to_jsonb(s) FROM sites s WHERE s.app_id=p.id AND sqlc.arg(detail)::boolean ORDER BY s.created_at LIMIT 1)::jsonb AS site
FROM page p LEFT JOIN accounts u ON u.id=p.created_by
ORDER BY CASE WHEN sqlc.arg(sort_by)::text='earliest_created' THEN p.created_at END,
         CASE WHEN sqlc.arg(sort_by)::text='recently_created' THEN p.created_at END DESC,
         p.updated_at DESC,p.id DESC;
