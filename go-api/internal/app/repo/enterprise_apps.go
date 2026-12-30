package repo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func enterpriseCreator(id pgtype.UUID, name, email *string) any {
	if !id.Valid || name == nil || email == nil {
		return nil
	}
	return domain.View{"id": id.String(), "name": *name, "email": *email}
}

func enterpriseSummary(r sqlc.EnterpriseAppsRow) domain.View {
	return domain.View{
		"id": r.ID, "name": r.Name, "description": r.Description, "mode": r.Mode,
		"icon_type": r.IconType, "icon": r.Icon, "icon_background": r.IconBackground,
		"workspace_id": r.Tenant, "workspace_name": r.WorkspaceName,
		"created_by": enterpriseCreator(r.Creator, r.CreatorName, r.CreatorEmail),
		"created_at": r.CreatedAt.Time.Unix(), "updated_at": r.UpdatedAt.Time.Unix(),
		"invocation_count_24h": r.Invocations,
	}
}

func enterprisePage(f domain.EnterpriseFilter) sqlc.EnterpriseAppsParams {
	return sqlc.EnterpriseAppsParams{Ordering: f.Ordering, Search: f.Search, Workspaces: f.Workspaces, Modes: f.Modes,
		PageOffset: int32((f.Page - 1) * f.Limit), PageLimit: int32(f.Limit),
		Since: pgtype.Timestamp{Time: time.Now().UTC().Add(-24 * time.Hour), Valid: true}}
}

func (s *Store) EnterpriseApps(ctx context.Context, f domain.EnterpriseFilter) (domain.Page, error) {
	q := sqlc.New(s.Pool)
	args := enterprisePage(f)
	rows, err := q.EnterpriseApps(ctx, args)
	if err != nil {
		return domain.Page{}, err
	}
	page := domain.Page{Page: f.Page, Limit: f.Limit, Data: make([]domain.View, 0, len(rows))}
	if len(rows) == 0 && args.PageOffset > 0 {
		args.PageLimit, args.PageOffset = 1, 0
		first, err := q.EnterpriseApps(ctx, args)
		if err != nil {
			return page, err
		}
		if len(first) > 0 {
			page.Total = first[0].Total
		}
	}
	for _, r := range rows {
		page.Total = r.Total
		item := enterpriseSummary(r)
		item["published"] = r.PublishedID != ""
		page.Data = append(page.Data, item)
	}
	page.HasMore = int64(f.Page*f.Limit) < page.Total
	return page, nil
}

func enterpriseVersion(id string, p sqlc.EnterprisePublicationRow) any {
	if id == "" || (!p.WorkflowCreated.Valid && !p.SnapshotCreated.Valid) {
		return nil
	}
	version := domain.View{"id": id, "version": p.Version, "version_number": p.VersionNumber, "marked_name": p.MarkedName, "marked_comment": p.MarkedComment,
		"created_by": enterpriseCreator(p.Creator, p.CreatorName, p.CreatorEmail), "published_at": p.WorkflowCreated.Time.Unix()}
	if p.SnapshotCreated.Valid {
		version["marked_comment"] = p.VersionNote
		if p.SnapshotNumber > 0 {
			version["version_number"] = p.SnapshotNumber
		}
		published := p.SnapshotCreated
		if p.Revised.Valid {
			published = p.Revised
		}
		version["published_at"] = published.Time.Unix()
	}
	return version
}

func (s *Store) EnterpriseApp(ctx context.Context, id string, endpoints domain.EnterpriseEndpoints) (domain.View, error) {
	args := enterprisePage(domain.EnterpriseFilter{Page: 1, Limit: 1})
	args.App = id
	q := sqlc.New(s.Pool)
	rows, err := q.EnterpriseApps(ctx, args)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, domain.ErrMissing
	}
	r := rows[0]
	p, err := q.EnterprisePublication(ctx, sqlc.EnterprisePublicationParams{Tenant: r.Tenant, App: id, Agent: r.AgentID, Published: r.PublishedID})
	if err != nil {
		return nil, err
	}
	item := enterpriseSummary(r)
	item["published_version_count"] = p.Versions
	item["published_version"] = enterpriseVersion(r.PublishedID, p)
	item["last_invoked_at"] = nil
	if r.LastInvokedAt.Valid {
		item["last_invoked_at"] = r.LastInvokedAt.Time.Unix()
	}
	item["failed_invocation_count_24h"] = r.Failed
	item["site"], item["api"], item["mcp_server"] = nil, nil, nil
	triggers := []domain.View{}
	manual := true
	if r.Mode == "workflow" {
		graph, err := domain.InspectGraph([]byte(p.Graph), true)
		if err != nil {
			return nil, err
		}
		manual = graph.Triggers == 0
		bindings, err := q.EnterpriseTriggers(ctx, sqlc.EnterpriseTriggersParams{Tenant: r.Tenant, App: id})
		if err != nil {
			return nil, err
		}
		for _, b := range bindings {
			var hook any
			if b.WebhookID != nil {
				hook = endpoints.Webhook + *b.WebhookID
			}
			triggers = append(triggers, domain.View{"id": b.ID, "node_id": b.NodeID, "title": b.Title, "trigger_type": b.TriggerType, "provider_name": b.ProviderName, "status": b.Status, "webhook_url": hook})
		}
	}
	item["triggers"] = triggers
	if manual {
		item["site"] = domain.View{"enabled": r.EnableSite, "code": p.Code, "app_base_url": endpoints.Web}
		item["api"] = domain.View{"enabled": r.EnableApi, "base_url": endpoints.API, "api_key_count": p.ApiKeys}
		if p.McpStatus != nil {
			item["mcp_server"] = domain.View{"status": p.McpStatus, "server_code": p.ServerCode}
		}
	}
	return item, nil
}

func (s *Store) EnterpriseExportScope(ctx context.Context, app, version string) (domain.Scope, error) {
	row, err := sqlc.New(s.Pool).EnterpriseExportScope(ctx, sqlc.EnterpriseExportScopeParams{App: app, VersionID: version})
	if err != nil {
		return domain.Scope{}, missing(err, domain.ErrMissing)
	}
	if row.IsDraft {
		return domain.Scope{}, domain.ErrRestoreDraft
	}
	sc := domain.Scope{App: app, Tenant: row.Tenant}
	if row.Mode == "agent" {
		sc.Agent, err = s.RosterAgentForApp(ctx, sc)
	}
	return sc, err
}
