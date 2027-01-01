package usecase

import (
	"context"
	"slices"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Service) ExternalMonitoring(ctx context.Context, sc domain.Scope, w domain.ExternalWindow, app string) (domain.View, error) {
	if !w.End.After(w.Start) || w.End.Sub(w.Start) > 366*24*time.Hour {
		return nil, domain.ErrExternalInput
	}
	access, err := s.ExternalAccess(ctx, sc, false, true)
	if err != nil {
		return nil, err
	}
	if _, _, err = s.Apps.ExternalDetail(ctx, sc); err != nil {
		return nil, err
	}
	if w.Zone == "" {
		profile, err := s.Auth.Accounts.Profile(ctx, sc.Account)
		if err != nil {
			return nil, err
		}
		w.Zone = "UTC"
		if profile.Zone != nil && *profile.Zone != "" {
			w.Zone = *profile.Zone
		}
	}
	if _, err = time.LoadLocation(w.Zone); err != nil || w.Zone == "Local" {
		return nil, domain.ErrExternalInput
	}
	if access.Role == "normal" {
		if app != "" {
			return nil, domain.ErrForbidden
		}
		w.AllApps = true
		return s.Apps.ExternalMetrics(ctx, sc, w)
	}
	user, _ := identity.Console(ctx)
	visible, err := s.Auth.VisibleApps(ctx, user, access.Permissions)
	if err != nil {
		return nil, err
	}
	canRead := func(id string) bool {
		return (visible.All || slices.Contains(visible.IDs, id)) && slices.Contains(access.Permissions.App.For(id), "app.acl.monitor")
	}
	if app != "" && !canRead(app) {
		return nil, domain.ErrForbidden
	}
	cohort, err := s.Apps.ExternalMonitoringApps(ctx, sc)
	if err != nil {
		return nil, err
	}
	apps := make([]domain.View, 0, len(cohort))
	for _, v := range cohort {
		id := v["id"].(string)
		if !canRead(id) {
			continue
		}
		apps = append(apps, v)
		if app == "" || app == id {
			w.Apps = append(w.Apps, id)
		}
	}
	result, err := s.Apps.ExternalMetrics(ctx, sc, w)
	if err != nil {
		return nil, err
	}
	result["apps"] = apps
	return result, nil
}
