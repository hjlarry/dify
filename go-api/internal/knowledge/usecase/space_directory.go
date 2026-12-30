package usecase

import (
	"context"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"golang.org/x/sync/errgroup"
	"golang.org/x/text/cases"
)

type SpaceDirectory interface {
	VisibleSpaces(context.Context, domain.SpaceFilter) ([]domain.RegisteredSpace, error)
	SpaceLabels(context.Context, string, []string) (map[string]domain.SpaceLabels, error)
}

func controlIDs(rows []domain.RegisteredSpace) []string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
}

func (s *Service) visibleSpaces(ctx context.Context, f domain.SpaceFilter) ([]domain.RegisteredSpace, error) {
	if err := s.SpaceGate.Require(ctx, f.Tenant); err != nil {
		return nil, err
	}
	rows, err := s.Store.VisibleSpaces(ctx, f)
	if err != nil || len(rows) == 0 {
		return rows, err
	}
	grants, err := s.Auth.Enterprise.KnowledgeSpacePermissions(ctx, f.Tenant, f.Account, controlIDs(rows))
	if err != nil {
		return nil, domain.ErrProductOperation
	}
	result := rows[:0]
	for _, row := range rows {
		row.Permissions = domain.SpacePermissions(row.Role, grants[row.ID])
		if slices.Contains(row.Permissions, commercial.SpaceRead) {
			result = append(result, row)
		}
	}
	return result, nil
}

func (s *Service) summaryBatch(ctx context.Context, f domain.SpaceFilter, rows []domain.RegisteredSpace) (map[string]domain.Object, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	if s.ReadKnowledge == nil {
		return nil, domain.ErrProductUpstream
	}
	remote := make([]string, len(rows))
	for i, r := range rows {
		remote[i] = r.Remote
	}
	grant, err := s.Spaces.grant(ctx, domain.SpaceAccess{
		SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: f.Tenant, User: f.Account, Role: "account"}, Channel: "interactive"},
		Operation:      "batchSpaceSummaries", Control: rows[0].ID, Batch: controlIDs(rows), SummarySpaces: remote,
	})
	if err != nil {
		return nil, err
	}
	data, err := s.ReadKnowledge(ctx, grant, nil)
	if err != nil {
		return nil, err
	}
	result, err := productResponse("KnowledgeFSBatchTechnicalSummaryResponse", data)
	if err != nil {
		return nil, err
	}
	summaries := make(map[string]domain.Object, len(rows))
	for _, item := range result["items"].([]any) {
		summary := item.(domain.Object)
		id := summary["knowledge_space_id"].(string)
		if !slices.Contains(remote, id) || summaries[id] != nil {
			return nil, domain.ErrProductUpstream
		}
		summaries[id] = summary
	}
	return summaries, nil
}

// Search must inspect every authorized active space before pagination.
// For ordinary reads, an incomplete batch only degrades the affected rows.
func (s *Service) summaries(ctx context.Context, f domain.SpaceFilter, rows []domain.RegisteredSpace, strict bool) (map[string]domain.Object, error) {
	active := make([]domain.RegisteredSpace, 0, len(rows))
	for _, row := range rows {
		if row.Ready() {
			active = append(active, row)
		}
	}
	if !strict {
		result, _ := s.summaryBatch(ctx, f, active)
		return result, nil
	}
	var group errgroup.Group
	group.SetLimit(4)
	batches := make([]map[string]domain.Object, (len(active)+99)/100)
	for i := range batches {
		batch := active[i*100 : min((i+1)*100, len(active))]
		group.Go(func() error {
			result, err := s.summaryBatch(ctx, f, batch)
			if err != nil || len(result) != len(batch) {
				return domain.ErrProductUpstream
			}
			batches[i] = result
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	result := make(map[string]domain.Object, len(active))
	for _, batch := range batches {
		for id, item := range batch {
			result[id] = item
		}
	}
	return result, nil
}

func (s *Service) SpaceDetail(ctx context.Context, tenant, account, id string) (domain.Object, error) {
	f := domain.SpaceFilter{Tenant: tenant, Account: account, Control: id}
	rows, err := s.visibleSpaces(ctx, f)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 || id == "" {
		return nil, domain.ErrProductSpace
	}
	summaries, _ := s.summaries(ctx, f, rows, false)
	return rows[0].Detail(summaries[rows[0].Remote]), nil
}

func (s *Service) ListSpaces(ctx context.Context, f domain.SpaceFilter) (domain.Object, error) {
	if f.Page < 1 || f.Limit < 1 || f.Limit > 100 {
		return nil, domain.ErrProductRequest
	}
	rows, err := s.visibleSpaces(ctx, f)
	if err != nil {
		return nil, err
	}
	var summaries map[string]domain.Object
	fold := cases.Fold()
	query := fold.String(strings.TrimSpace(f.Search))
	if query != "" {
		if len(rows) > 1000 {
			return nil, domain.ErrProductOperation
		}
		summaries, err = s.summaries(ctx, f, rows, true)
		if err != nil {
			return nil, err
		}
		rows = slices.DeleteFunc(rows, func(row domain.RegisteredSpace) bool {
			summary := knowledgeRow(summaries[row.Remote])
			for _, value := range []string{row.Key, summary.text("name"), summary.text("slug"), summary.text("description")} {
				if strings.Contains(fold.String(value), query) {
					return false
				}
			}
			return true
		})
	}
	start := len(rows)
	if f.Page-1 <= len(rows)/f.Limit {
		start = (f.Page - 1) * f.Limit
	}
	end := min(start+f.Limit, len(rows))
	page := rows[start:end]
	items := make([]domain.Object, len(page))
	if len(page) > 0 {
		if query == "" {
			summaries, _ = s.summaries(ctx, f, page, false)
		}
		labels, err := s.Store.SpaceLabels(ctx, f.Tenant, controlIDs(page))
		if err != nil {
			return nil, err
		}
		for i, row := range page {
			item := row.Detail(summaries[row.Remote])
			item["tags"] = labels[row.ID].Tags
			item["linked_apps"] = labels[row.ID].Apps
			items[i] = item
		}
	}
	return domain.Object{"data": items, "page": f.Page, "limit": f.Limit, "has_more": end < len(rows)}, nil
}
