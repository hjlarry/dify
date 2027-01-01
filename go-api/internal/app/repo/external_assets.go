package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

const externalAsset = `jsonb_build_object(
 'id',g.id,'tenant_id',g.tenant_id,'name',g.name,'description',g.description,'role',g.role,
 'icon_type',g.icon_type,'icon',g.icon,'icon_background',g.icon_background,
 'enabled',h.enabled,'tracing_enabled',h.tracing_enabled,'active_connection_revision_id',h.active_connection_revision_id,
 'metadata_revision',h.metadata_revision,'row_version',h.row_version,'test_display_generation',h.test_display_generation,
 'overrides',h.overrides,'created_by',coalesce(g.created_by::text,''),'created_at',g.created_at AT TIME ZONE 'UTC',
 'updated_at',g.updated_at AT TIME ZONE 'UTC','deleted_at',h.deleted_at,'reference_count',NULL,
 'tags',coalesce((SELECT jsonb_agg(jsonb_build_object('id',t.id,'type',t.type,'name',t.name) ORDER BY t.name,t.id)
 FROM tags t JOIN tag_bindings b ON b.tag_id=t.id AND b.tenant_id=t.tenant_id
 WHERE t.type='agent' AND b.target_id=g.id AND t.tenant_id=g.tenant_id),'[]'::jsonb))`

const externalJoin = ` FROM agents g JOIN external_agent_heads h ON h.agent_id=g.id AND h.tenant_id=g.tenant_id `
const activeExternal = ` g.tenant_id=$1 AND g.agent_kind='external_a2a' AND g.status='active' AND h.deleted_at IS NULL `

func externalNotFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrAgentMissing
	}
	return err
}

func (s *Store) ExternalRoster(ctx context.Context, sc domain.Scope, f domain.ExternalFilter) (domain.ExternalPage, error) {
	// Compute counts on the same snapshot before applying status and page filters.
	var result domain.ExternalPage
	err := s.Pool.QueryRow(ctx, `WITH cohort AS (
 SELECT g.id,h.enabled,CASE WHEN $7='created_at' THEN g.created_at ELSE g.updated_at END AS sort_time
 `+externalJoin+` WHERE `+activeExternal+`
 AND ($2::boolean OR g.id=ANY($3::uuid[]))
 AND strpos(lower(g.name),lower($4::text))>0
 AND (NOT $5::boolean OR g.created_by=$6)
 AND NOT EXISTS (SELECT 1 FROM unnest($8::uuid[]) tag(id) WHERE NOT EXISTS (
   SELECT 1 FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id
   WHERE b.tenant_id=g.tenant_id AND b.target_id=g.id AND b.tag_id=tag.id AND t.type='agent'))
 ), selected AS (
 SELECT id,row_number() OVER(ORDER BY CASE WHEN $9::boolean THEN sort_time END,
 CASE WHEN NOT $9::boolean THEN sort_time END DESC,id) AS pos FROM cohort
 WHERE $10::boolean IS NULL OR enabled=$10 ORDER BY pos LIMIT $11 OFFSET $12
 )
 SELECT count(*) FILTER (WHERE enabled),count(*) FILTER (WHERE NOT enabled),
 coalesce((SELECT jsonb_agg(`+externalAsset+` ORDER BY selected.pos) `+externalJoin+`
 JOIN selected ON selected.id=g.id WHERE `+activeExternal+`),'[]'::jsonb) FROM cohort`,
		sc.Tenant, f.Unrestricted, f.Permitted, f.Search, f.OnlyMine, sc.Account, f.Sort, f.Tags, f.Ascending, f.Enabled, f.Limit, (f.Page-1)*f.Limit).Scan(&result.Enabled, &result.Disabled, &result.Items)
	result.Page, result.Limit = f.Page, f.Limit
	if f.Enabled == nil || *f.Enabled {
		result.Total += result.Enabled
	}
	if f.Enabled == nil || !*f.Enabled {
		result.Total += result.Disabled
	}
	return result, err
}

func (s *Store) ExternalDetail(ctx context.Context, sc domain.Scope) (domain.View, domain.Connection, error) {
	var asset domain.View
	var c domain.Connection
	err := s.Pool.QueryRow(ctx, `SELECT `+externalAsset+`,r.id::text,r.endpoint,r.interface_url,r.auth_type,
 coalesce(r.credential_ciphertext,'')<>'',r.auth_check,r.verified_at,
 jsonb_build_object('id',r.created_by,'name',a.name),r.created_at,r.profile,r.agent_card,r.capabilities`+externalJoin+`
 JOIN external_agent_connection_revisions r ON r.tenant_id=g.tenant_id AND r.agent_id=g.id AND r.id=h.active_connection_revision_id
 LEFT JOIN accounts a ON a.id=r.created_by WHERE `+activeExternal+` AND g.id=$2`, sc.Tenant, sc.Agent).Scan(&asset, &c.ID, &c.Endpoint, &c.Interface, &c.AuthType, &c.HasCredential, &c.AuthCheck, &c.Verified, &c.SavedBy, &c.Saved, &c.Profile, &c.Card, &c.Capabilities)
	c.Card = domain.DisplayCard(c.Card)
	return asset, c, externalNotFound(err)
}

func (s *Store) ExternalReferences(ctx context.Context, sc domain.Scope, targets []string, visible identity.Visibility) ([]domain.View, error) {
	// Only the shared draft and current published version can establish a reference.
	rows, err := s.Pool.Query(ctx, `WITH refs AS (
 SELECT b.agent_id AS target,b.app_id,NULL::uuid AS parent,b.node_id
 FROM workflow_agent_node_bindings b JOIN apps a ON a.tenant_id=b.tenant_id AND a.id=b.app_id
 JOIN workflows w ON w.tenant_id=b.tenant_id AND w.app_id=a.id AND w.id=b.workflow_id
 WHERE b.tenant_id=$1 AND b.agent_id=ANY($2::uuid[]) AND
 ((b.workflow_version='draft' AND w.version='draft') OR a.workflow_id=b.workflow_id)
 UNION ALL
 SELECT x.id,g.app_id,g.id,NULL FROM agents g
 LEFT JOIN agent_config_drafts d ON d.agent_id=g.id AND d.tenant_id=g.tenant_id AND d.draft_type='draft'
 AND d.account_id IS NULL AND d.draft_owner_key=''
 LEFT JOIN agent_config_snapshots v ON v.agent_id=g.id AND v.tenant_id=g.tenant_id AND v.id=g.active_config_snapshot_id
 AND EXISTS (SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
 AND r.current_snapshot_id=v.id AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version'))
 CROSS JOIN unnest($2::uuid[]) x(id)
 WHERE g.tenant_id=$1 AND g.scope='roster' AND g.agent_kind='dify_agent' AND g.status='active'
 AND ($3::boolean OR g.id=ANY($4::uuid[])) AND
 (coalesce(d.config_snapshot::jsonb->'call_agents','[]')||coalesce(v.config_snapshot::jsonb->'call_agents','[]'))
 @> jsonb_build_array(jsonb_build_object('kind','external','agent_id',x.id))
 )
 SELECT jsonb_build_object('target_id',r.target,'agent_id',min(r.parent::text),'app_id',a.id,
 'name',a.name,'mode',a.mode,'node_ids',coalesce(jsonb_agg(DISTINCT r.node_id ORDER BY r.node_id) FILTER (WHERE r.node_id IS NOT NULL),'[]'),
 'icon_type',a.icon_type,'icon',a.icon,'icon_background',a.icon_background)
 FROM refs r JOIN apps a ON a.id=r.app_id AND a.tenant_id=$1 AND a.status='normal'
 GROUP BY r.target,a.id ORDER BY a.name,a.id`, sc.Tenant, targets, visible.All, visible.IDs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[domain.View])
}

func (s *Store) ExternalInFlight(ctx context.Context, sc domain.Scope) (bool, error) {
	var active bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM external_agent_invocations WHERE tenant_id=$1 AND agent_id=$2 AND
 (local_state IN ('queued','waiting','retry_pending') OR submission_state IN ('send_started','submission_unknown')
 OR remote_task_id IS NOT NULL AND coalesce(remote_state,'') NOT IN ('completed','failed','canceled','rejected')))
 OR EXISTS(SELECT 1 FROM external_agent_context_slots WHERE tenant_id=$1 AND agent_id=$2 AND
 (reserved_invocation_id IS NOT NULL OR unresolved))`, sc.Tenant, sc.Agent).Scan(&active)
	return active, err
}

func (s *Store) ExternalOperation(ctx context.Context, sc domain.Scope, id string) (domain.View, error) {
	var op domain.View
	err := s.Pool.QueryRow(ctx, `SELECT jsonb_build_object('id',id,'kind',kind,'resource_id',resource_id,'result',result)
 FROM external_agent_operations WHERE tenant_id=$1 AND actor_id=$2 AND id=$3`, sc.Tenant, sc.Account, id).Scan(&op)
	return op, externalNotFound(err)
}
