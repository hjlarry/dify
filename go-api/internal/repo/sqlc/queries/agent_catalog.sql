-- name: InviteAgents :one
-- Invitations require a configured model and a callable publication. An
-- app-backed Agent's initial create_version alone is not a publication.
WITH eligible AS (
 SELECT g.id,g.updated_at FROM agents g
 WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.agent_kind='dify_agent'
  AND g.scope='roster' AND g.status='active' AND g.active_config_has_model AND g.active_config_snapshot_id IS NOT NULL
  AND (sqlc.arg(unrestricted)::boolean OR g.id::text=ANY(sqlc.arg(permitted)::text[]))
  AND (sqlc.arg(keyword)::text='' OR strpos(lower(g.name),lower(sqlc.arg(keyword)::text))>0)
  AND (NOT (g.source='agent_app' OR (g.source='imported' AND g.app_id IS NOT NULL)) OR EXISTS(
   SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
   AND r.current_snapshot_id=g.active_config_snapshot_id
   AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))
  AND NOT EXISTS(SELECT 1 FROM unnest(sqlc.arg(tags)::text[]) selected(tag) WHERE NOT EXISTS(
   SELECT 1 FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id AND t.type='agent'
   WHERE b.tenant_id=g.tenant_id AND b.target_id=g.id AND t.id::text=selected.tag))
), page AS (
 SELECT id FROM eligible ORDER BY updated_at DESC,id LIMIT sqlc.arg(page_limit)::int OFFSET sqlc.arg(page_offset)::bigint
)
SELECT (SELECT count(*) FROM eligible)::bigint AS total,coalesce(jsonb_agg(jsonb_build_object(
 'id',g.id,'name',g.name,'description',g.description,'role',coalesce(g.role,''),
 'icon_type',g.icon_type,'icon',g.icon,'icon_background',g.icon_background,'agent_kind',g.agent_kind,'scope',g.scope,'source',g.source,
 'app_id',g.app_id,'backing_app_id',g.backing_app_id,'hidden_app_backed',false,
 'workflow_id',g.workflow_id,'workflow_node_id',g.workflow_node_id,'active_config_snapshot_id',g.active_config_snapshot_id,
 'active_config_is_published',g.active_config_is_published,'status',g.status,'created_by',g.created_by,'updated_by',g.updated_by,
 'archived_by',g.archived_by,'archived_at',floor(extract(epoch FROM g.archived_at)),
 'created_at',floor(extract(epoch FROM g.created_at)),'updated_at',floor(extract(epoch FROM g.updated_at)),
 'active_config_snapshot',CASE WHEN v.id IS NOT NULL THEN jsonb_build_object(
  'id',v.id,'agent_id',v.agent_id,'version',v.version,'display_version',v.version,'snapshot_version',v.version,
  'summary',v.summary,'version_note',v.version_note,'created_by',v.created_by,'created_at',floor(extract(epoch FROM v.created_at))) END,
 'existing_node_ids',(SELECT coalesce(jsonb_agg(b.node_id ORDER BY b.node_id),'[]')
  FROM workflow_agent_node_bindings b JOIN workflows w ON w.id=b.workflow_id AND w.tenant_id=b.tenant_id
  WHERE b.tenant_id=g.tenant_id AND b.agent_id=g.id AND w.app_id::text=sqlc.arg(app)::text AND w.version='draft')
) ORDER BY g.updated_at DESC,g.id),'[]')::jsonb AS items
FROM page p JOIN agents g ON g.id=p.id
LEFT JOIN agent_config_snapshots v ON v.id=g.active_config_snapshot_id AND v.tenant_id=g.tenant_id AND v.agent_id=g.id;

-- name: RosterReferences :many
-- Draft and published workflow bindings count once per app. Ignore stale
-- workflow releases. Direct Agent callers come only from an accessible
-- caller's shared draft or published config, never its personal Build copy.
WITH targets AS (
 SELECT id,tenant_id,app_id FROM agents WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND id=ANY(sqlc.arg(target_ids)::text[]::uuid[]) AND status='active' AND agent_kind='dify_agent'
), bound AS (
 SELECT b.agent_id,b.app_id,b.workflow_id,b.workflow_version,
  jsonb_agg(DISTINCT b.node_id ORDER BY b.node_id) AS nodes
 FROM workflow_agent_node_bindings b
 JOIN targets t ON t.tenant_id=b.tenant_id AND t.id=b.agent_id
 JOIN apps a ON a.tenant_id=b.tenant_id AND a.id=b.app_id AND a.status='normal'
 JOIN workflows w ON w.id=b.workflow_id AND w.app_id=a.id AND w.tenant_id=a.tenant_id AND w.version=b.workflow_version
 WHERE b.binding_type='roster_agent' AND (b.workflow_version='draft' OR a.workflow_id=b.workflow_id)
 GROUP BY b.agent_id,b.app_id,b.workflow_id,b.workflow_version
), callers AS (
 SELECT g.id AS parent,g.app_id,
  (coalesce(d.config_snapshot::jsonb->'call_agents','[]') || coalesce(v.config_snapshot::jsonb->'call_agents','[]')) AS candidates
 FROM agents g JOIN apps a ON a.tenant_id=g.tenant_id AND a.id=g.app_id AND a.mode='agent' AND a.status='normal'
 LEFT JOIN agent_config_drafts d ON d.tenant_id=g.tenant_id AND d.agent_id=g.id AND d.draft_type='draft'
  AND d.account_id IS NULL AND d.draft_owner_key=''
 LEFT JOIN agent_config_snapshots v ON v.tenant_id=g.tenant_id AND v.agent_id=g.id AND v.id=g.active_config_snapshot_id
  AND EXISTS (SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
   AND r.current_snapshot_id=g.active_config_snapshot_id
   AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version'))
 WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.scope='roster' AND g.source IN ('agent_app','imported')
  AND g.agent_kind='dify_agent' AND g.status='active'
  AND (sqlc.arg(unrestricted)::boolean OR g.id::text=ANY(sqlc.arg(permitted)::text[]))
), direct AS (
 SELECT DISTINCT ON (t.id,c.app_id) t.id AS agent_id,c.parent,c.app_id
 FROM callers c CROSS JOIN LATERAL jsonb_array_elements(c.candidates) target(ref)
 JOIN targets t ON t.id::text=target.ref->>'agent_id'
 WHERE c.parent<>t.id AND c.app_id IS DISTINCT FROM t.app_id AND target.ref->>'kind'='dify'
  AND target.ref=jsonb_build_object('kind','dify','agent_id',t.id)
 ORDER BY t.id,c.app_id,c.parent
), refs AS (
 SELECT agent_id,app_id FROM bound UNION SELECT agent_id,app_id FROM direct
)
SELECT t.id::text AS agent,
 (SELECT count(*) FROM refs r WHERE r.agent_id=t.id)::bigint AS reference_count,
 (SELECT coalesce(jsonb_agg(jsonb_build_object('agent_id',d.parent,'app_id',a.id,'app_name',a.name,'app_icon_type',a.icon_type,
  'app_icon',a.icon,'app_icon_background',a.icon_background,'app_updated_at',floor(extract(epoch FROM a.updated_at)))
  ORDER BY a.updated_at DESC,a.id),'[]') FROM direct d JOIN apps a ON a.id=d.app_id
   WHERE d.agent_id=t.id)::jsonb AS calling,
 (SELECT coalesce(jsonb_agg(jsonb_build_object('app_id',a.id,'app_name',a.name,'app_icon_type',a.icon_type,'app_icon',a.icon,
  'app_icon_background',a.icon_background,'app_mode',a.mode,'app_updated_at',floor(extract(epoch FROM a.updated_at)),
  'workflow_id',b.workflow_id,'workflow_version',b.workflow_version,'node_ids',b.nodes)
  ORDER BY a.updated_at DESC,lower(a.name),a.id),'[]') FROM bound b JOIN apps a ON a.id=b.app_id
  WHERE b.agent_id=t.id AND b.workflow_version<>'draft')::jsonb AS published,
 (SELECT coalesce(jsonb_agg(jsonb_build_object('id',tag.id,'type',tag.type,'name',tag.name) ORDER BY tag.created_at,tag.id),'[]')
  FROM tags tag JOIN tag_bindings tb ON tb.tenant_id=tag.tenant_id AND tb.tag_id=tag.id
  WHERE tag.tenant_id=t.tenant_id AND tb.target_id=t.id AND tag.type='agent')::jsonb AS tags
FROM targets t;

-- name: AgentAppPage :one
-- Publication counters retain all other filters. A separate selected CTE
-- keeps both counts available on empty pages and out-of-range offsets.
WITH eligible AS (
 SELECT a.id AS app,g.id AS agent,coalesce(g.backing_app_id,a.id) AS backing,coalesce(g.role,'') AS role,
  a.created_at,a.updated_at,(g.active_config_snapshot_id IS NOT NULL AND g.active_config_is_published) AS published
 FROM apps a JOIN agents g ON g.tenant_id=a.tenant_id AND g.app_id=a.id
 WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND NOT a.is_universal AND a.status='normal' AND a.mode='agent'
  AND g.status='active' AND g.agent_kind='dify_agent' AND g.scope='roster' AND g.source IN ('agent_app','imported')
  AND ((sqlc.arg(only_mine)::boolean AND a.created_by=sqlc.arg(account)::text::uuid)
   OR (NOT sqlc.arg(only_mine)::boolean AND (sqlc.arg(unrestricted)::boolean OR a.maintainer=sqlc.arg(account)::text::uuid
    OR g.id::text=ANY(sqlc.arg(permitted)::text[]))))
  AND (coalesce(cardinality(sqlc.arg(creators)::text[]),0)=0 OR a.created_by::text=ANY(sqlc.arg(creators)::text[]))
  AND (sqlc.arg(search)::text='' OR strpos(lower(a.name),lower(left(sqlc.arg(search)::text,30)))>0)
  AND NOT EXISTS(SELECT 1 FROM unnest(sqlc.arg(tags)::text[]) selected(tag) WHERE NOT EXISTS(
   SELECT 1 FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id AND t.type='agent'
   WHERE b.tenant_id=g.tenant_id AND b.target_id=g.id AND t.id::text=selected.tag))
), selected AS (
 SELECT * FROM eligible WHERE sqlc.narg(published)::boolean IS NULL OR published=sqlc.narg(published)::boolean
), page AS (
 SELECT s.*,row_number() OVER (ORDER BY
  CASE WHEN sqlc.arg(sort_by)::text='earliest_created' THEN s.created_at END,
  CASE WHEN sqlc.arg(sort_by)::text='recently_created' THEN s.created_at END DESC,s.updated_at DESC,s.app DESC) AS rank
 FROM selected s ORDER BY rank LIMIT sqlc.arg(page_limit)::int OFFSET sqlc.arg(page_offset)::bigint
)
SELECT (SELECT count(*) FROM selected)::bigint AS total,(SELECT count(*) FROM eligible WHERE published)::bigint AS published_count,
 (SELECT count(*) FROM eligible WHERE NOT published)::bigint AS draft_count,
 coalesce(jsonb_agg(jsonb_build_object('app',p.app,'agent',p.agent,'backing',p.backing,'role',p.role,'published',p.published,
  'conversation',c.id) ORDER BY p.rank),'[]')::jsonb AS items
FROM page p LEFT JOIN agent_debug_conversations d ON d.tenant_id=sqlc.arg(tenant)::text::uuid
 AND d.agent_id=p.agent AND d.account_id=sqlc.arg(account)::text::uuid AND d.draft_type='debug_build'
LEFT JOIN conversations c ON c.id=d.conversation_id AND c.app_id=p.backing AND c.from_source='console'
 AND c.from_account_id=d.account_id AND NOT c.is_deleted;
