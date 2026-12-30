package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

func privileged(ctx context.Context, sc domain.Scope) bool {
	actor, ok := identity.Console(ctx)
	return ok && actor.ID == sc.Tenant && actor.AccountID == sc.Account && (actor.Role == "owner" || actor.Role == "admin")
}

func (s *Service) checkExportPlan(ctx context.Context, sc domain.Scope) error {
	if !s.Auth.Config.BillingEnabled {
		return nil
	}
	if s.Auth.SaaS == nil {
		return domain.ErrExportUnavailable
	}
	plans, err := s.Auth.SaaS.Plans(ctx, []string{sc.Tenant})
	if err != nil {
		return identity.Reject(503, "service_unavailable", "Billing entitlement is temporarily unavailable.")
	}
	if plans[sc.Tenant] != "professional" && plans[sc.Tenant] != "team" {
		return domain.ErrExportPaid
	}
	return nil
}

func (s *Service) exportTarget(ctx context.Context, sc domain.Scope, kind, id string) (domain.ExportTarget, error) {
	var target domain.ExportTarget
	scene, resource := "app_log_and_annotation", "app"
	switch kind {
	case "workflow", "conversation":
	case "agent":
		scene, resource = "agent_log_manage", "agent"
	default:
		return target, identity.Reject(400, "invalid_param", "Invalid log export kind.")
	}
	if s.Auth.Config.RBACEnabled {
		if s.Auth.Enterprise == nil {
			return target, domain.ErrExportUnavailable
		}
		allowed, err := s.Auth.Enterprise.CheckAccess(ctx, sc.Tenant, sc.Account, scene, resource, id)
		if err != nil {
			return target, err
		}
		if !allowed {
			return target, domain.ErrExportForbidden
		}
	}
	return s.Apps.ExportTarget(ctx, sc, kind, id)
}

func (s *Service) ListExportResults(ctx context.Context, sc domain.Scope, offset int) (domain.ExportPage, error) {
	empty := domain.ExportPage{Results: []domain.ExportResult{}}
	if !privileged(ctx, sc) {
		return empty, nil
	}
	page, err := s.Apps.ListExportResults(ctx, sc, offset)
	if err != nil {
		return empty, domain.ErrExportUnavailable
	}
	if !page.Active && page.Next == nil && len(page.Results) == 0 {
		return empty, nil
	}
	if err = s.checkExportPlan(ctx, sc); errors.Is(err, domain.ErrExportPaid) {
		return empty, nil
	} else if err != nil {
		return empty, err
	}
	names := map[[2]string]string{}
	visible := []domain.ExportResult{}
	for _, result := range page.Results {
		key := [2]string{result.Kind, result.Target}
		name, ok := names[key]
		if !ok {
			target, err := s.exportTarget(ctx, sc, result.Kind, result.Target)
			if err != nil && !errors.Is(err, domain.ErrExportForbidden) && !errors.Is(err, domain.ErrMissing) {
				return empty, err
			}
			name = target.Name
			names[key] = name
		}
		if name != "" {
			result.Name = name
			visible = append(visible, result)
		}
	}
	page.Results = visible
	return page, nil
}

func (s *Service) AdmitExport(ctx context.Context, sc domain.Scope, kind, id string) (domain.ExportTarget, error) {
	if !privileged(ctx, sc) {
		return domain.ExportTarget{}, domain.ErrExportForbidden
	}
	if err := s.checkExportPlan(ctx, sc); err != nil {
		return domain.ExportTarget{}, err
	}
	return s.exportTarget(ctx, sc, kind, id)
}

func (s *Service) DismissExport(ctx context.Context, sc domain.Scope, kind, id, task string) error {
	if _, err := s.AdmitExport(ctx, sc, kind, id); err != nil {
		return err
	}
	if err := s.Apps.DismissExport(ctx, sc, kind, id, task); err != nil {
		return domain.ErrExportUnavailable
	}
	return nil
}

func (s *Service) LatestExport(ctx context.Context, sc domain.Scope, kind, target string) (*domain.ExportTask, error) {
	if _, err := s.AdmitExport(ctx, sc, kind, target); err != nil {
		return nil, err
	}
	return s.Apps.LatestExport(ctx, sc, kind, target)
}

func (s *Service) ExportStatus(ctx context.Context, sc domain.Scope, kind, target, id string) (domain.ExportTask, error) {
	if _, err := s.AdmitExport(ctx, sc, kind, target); err != nil {
		return domain.ExportTask{}, err
	}
	return s.Apps.GetExport(ctx, sc, kind, target, id)
}

func (s *Service) CancelExport(ctx context.Context, sc domain.Scope, kind, target, id string) (domain.ExportTask, error) {
	t, err := s.ExportStatus(ctx, sc, kind, target, id)
	if err != nil {
		return domain.ExportTask{}, err
	}
	return s.Apps.CancelExport(ctx, t, sc.Account)
}

func (s *Service) RetryExport(ctx context.Context, sc domain.Scope, kind, target, id string) (domain.ExportTask, error) {
	t, err := s.ExportStatus(ctx, sc, kind, target, id)
	if err != nil {
		return domain.ExportTask{}, err
	}
	retry, err := t.Retry(sc.Account, time.Now())
	if err != nil {
		return domain.ExportTask{}, err
	}
	if err = s.Apps.SaveExport(ctx, retry, id); err != nil {
		return domain.ExportTask{}, err
	}
	// A duplicate request can observe the same retry after it has started.
	return s.Apps.GetExport(ctx, sc, kind, target, retry.ID)
}

func (s *Service) ResolveExportFilters(ctx context.Context, sc domain.Scope, kind string, filters *domain.ExportFilters, start, end string) error {
	if kind == "workflow" {
		return nil
	}
	dates, err := s.statisticDates(ctx, sc.Account, start, end)
	if err != nil {
		return err
	}
	if !dates.Start.IsZero() {
		filters.Start = &dates.Start
	}
	if !dates.End.IsZero() {
		// Conversation logs include the whole last minute. Agent Logs use a half-open range.
		if kind == "conversation" {
			dates.End = dates.End.Add(time.Minute - time.Microsecond)
		}
		filters.End = &dates.End
	}
	return nil
}

func (s *Service) AgentExportSelection(ctx context.Context, sc domain.Scope, filters domain.ExportFilters, submitting bool) (domain.LogSelection, error) {
	return s.agentExportSelection(ctx, sc, filters, submitting, s.VisibleCallers)
}

func (s *Service) agentExportSelection(ctx context.Context, sc domain.Scope, filters domain.ExportFilters, submitting bool, lookup func(context.Context, domain.Scope) ([]domain.LogIdentity, error)) (domain.LogSelection, error) {
	var empty domain.LogSelection
	var keys map[string]string
	for _, raw := range filters.Sources {
		source, err := domain.ParseLogSource(raw)
		if err != nil {
			return empty, domain.Invalid("Unsupported source: " + raw)
		}
		if source.Kind == "all" {
			break
		}
		if source.Caller == "" {
			continue
		}
		if keys == nil {
			callers, err := lookup(ctx, sc)
			if err != nil {
				return empty, err
			}
			keys = map[string]string{}
			for _, caller := range callers {
				keys[s.CallerSourceID(sc, caller.ID)] = caller.ID
			}
		}
		if submitting && keys[source.Caller] == "" {
			return empty, domain.Invalid("Unsupported Agent log source.")
		}
	}
	q := domain.LogQuery{Sources: filters.Sources, Users: filters.Users, Accounts: filters.Accounts}
	dates := domain.StatisticRange{}
	if filters.Start != nil {
		dates.Start = *filters.Start
	}
	if filters.End != nil {
		dates.End = *filters.End
	}
	return q.Select(sc.App, dates, keys)
}
