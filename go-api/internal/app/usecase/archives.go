package usecase

import (
	"context"
	"encoding/hex"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Service) ArchiveAccess(ctx context.Context, remove bool) error {
	actor, ok := identity.Console(ctx)
	if !ok {
		return identity.ErrSession
	}
	if s.Auth.Config.Edition != "CLOUD" {
		return identity.Reject(404, "not_found", "Not found.")
	}
	if s.Auth.Config.RBACEnabled {
		allowed, err := s.Auth.Enterprise.CheckPermission(ctx, actor.ID, actor.AccountID, "workspace.role.manage", "")
		if err != nil {
			return err
		}
		if !allowed {
			return domain.ErrForbidden
		}
	} else if actor.Role != "owner" && actor.Role != "admin" {
		return domain.ErrForbidden
	}
	if remove && actor.Role != "owner" {
		return identity.Reject(403, "forbidden", "Only workspace owners may delete workflow run archives.")
	}
	return s.Auth.CheckPaidWorkspace(ctx, actor.ID)
}

// The catalog is a timestamp without time zone in the original schema.
// Redis task times use UTC with an explicit zone.
func archiveDate(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	if t.Nanosecond() == 0 {
		return t.UTC().Format("2006-01-02T15:04:05")
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000")
}

func (s *Service) MonthlyArchives(ctx context.Context, sc domain.Scope) (domain.View, error) {
	rows, err := s.Apps.ArchiveIndex(ctx, sc.Tenant, archive.Period{})
	if err != nil {
		return nil, err
	}
	months := archive.Group(rows)
	ids := make([]string, 0, len(months))
	for _, m := range months {
		if m.Deletion == "" {
			ids = append(ids, m.DownloadID(sc.Tenant))
		}
	}
	// The durable index remains available during a temporary cache outage.
	cached, err := s.Apps.ArchiveDownloads(ctx, sc.Tenant, ids)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	result := make([]domain.View, 0, len(months))
	var runs, total int64
	var latest time.Time
	for _, m := range months {
		item := domain.View{"year": m.Year, "month": m.Month, "bundle_count": len(m.Bundles), "workflow_run_count": m.Runs, "row_count": m.Rows, "archive_bytes": m.Bytes, "latest_archived_at": archiveDate(m.Latest), "download_task": nil, "deletion_status": nil}
		if m.Deletion != "" {
			item["deletion_status"] = m.Deletion
		} else if t, ok := cached[m.DownloadID(sc.Tenant)]; ok && t.Period == m.Period {
			item["download_task"] = t.Download
		}
		result = append(result, item)
		runs += m.Runs
		total += m.Bytes
		if latest.Before(m.Latest) {
			latest = m.Latest
		}
	}
	return domain.View{"months": result, "summary": domain.View{"archived_month_count": len(months), "workflow_run_count": runs, "archive_bytes": total, "latest_archived_at": archiveDate(latest)}}, nil
}

func (s *Service) CreateArchiveDownload(ctx context.Context, sc domain.Scope, p archive.Period) (archive.Download, error) {
	var empty archive.Download
	rows, err := s.Apps.ArchiveIndex(ctx, sc.Tenant, p)
	if err != nil {
		return empty, err
	}
	if len(rows) == 0 {
		return empty, identity.Reject(404, "not_found", "Workflow run archive not found: "+p.String())
	}
	m := archive.Group(rows)[0]
	if m.Deletion != "" {
		return empty, identity.Reject(409, "conflict", "This workflow run archive is being permanently deleted.")
	}
	t, err := s.Apps.QueueArchive(ctx, sc.Tenant, sc.Account, m)
	return t.Download, err
}

func (s *Service) ArchiveDownload(ctx context.Context, sc domain.Scope, id string, file bool) (archive.Download, string, error) {
	var empty archive.Download
	missing := identity.Reject(404, "not_found", "Workflow run archive download not found: "+id)
	if _, err := hex.DecodeString(id); len(id) != 32 || err != nil {
		return empty, "", missing
	}
	tasks, err := s.Apps.ArchiveDownloads(ctx, sc.Tenant, []string{id})
	if err != nil {
		return empty, "", err
	}
	t, ok := tasks[id]
	if !ok {
		return empty, "", missing
	}
	rows, err := s.Apps.ArchiveIndex(ctx, sc.Tenant, t.Period)
	if err != nil {
		return empty, "", err
	}
	if _, ok := t.Select(rows); !ok {
		return empty, "", identity.Reject(404, "not_found", "This workflow run archive is no longer available.")
	}
	if !file {
		return t.Download, "", nil
	}
	if t.Status != archive.Ready || t.Key == "" || t.Filename == nil || *t.Filename == "" {
		return empty, "", identity.Reject(409, "conflict", "Workflow run archive download is not ready: "+id)
	}
	ttl := min(time.Hour, max(time.Second, time.Until(t.Expires).Truncate(time.Second)))
	url, err := s.Archives.Sign(ctx, t, ttl)
	return t.Download, url, err
}

func (s *Service) DeleteArchive(ctx context.Context, sc domain.Scope, p archive.Period) (domain.View, error) {
	status, err := s.Apps.RequestArchiveDeletion(ctx, archive.WorkspaceMonth{Tenant: sc.Tenant, Period: p})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "workflow archive deletion requested", "audit", true, "tenant_id", sc.Tenant, "account_id", sc.Account, "month", p.String(), "status", status)
	return domain.View{"year": p.Year, "month": p.Month, "status": status, "error": nil}, nil
}
