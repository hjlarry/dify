package usecase

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

// Links from the workspace results list can refer to a workspace other
// than the active one. Check membership without changing the session.
func (s *Service) ExportFileAccess(ctx context.Context, sc domain.Scope, workspace, kind, target string) (domain.Scope, error) {
	if workspace == "" {
		_, err := s.AdmitExport(ctx, sc, kind, target)
		return sc, err
	}
	actor, ok := identity.Console(ctx)
	if !ok || actor.AccountID != sc.Account {
		return sc, domain.ErrExportForbidden
	}
	spaces, err := s.Auth.Accounts.Workspaces(ctx, sc.Account)
	if err != nil {
		return sc, err
	}
	for _, w := range spaces {
		if w.ID != workspace || w.Status != "normal" || w.Role != "owner" && w.Role != "admin" {
			continue
		}
		sc.Tenant = workspace
		if err = s.checkExportPlan(ctx, sc); err != nil {
			return sc, err
		}
		_, err = s.exportTarget(ctx, sc, kind, target)
		return sc, err
	}
	return sc, domain.ErrExportForbidden
}

func (s *Service) ExportLink(ctx context.Context, sc domain.Scope, workspace, kind, target, id string) (domain.ExportLink, error) {
	var empty domain.ExportLink
	sc, err := s.ExportFileAccess(ctx, sc, workspace, kind, target)
	if err != nil {
		return empty, err
	}
	t, err := s.Apps.GetExport(ctx, sc, kind, target, id)
	if err != nil {
		return empty, err
	}
	now := time.Now().UTC()
	key, remaining, err := t.Download(now)
	if err != nil {
		return empty, err
	}
	file := domain.ExportFile{Tenant: sc.Tenant, Kind: kind, Target: target, Task: id}
	if s.Auth.Config.Edition == "CLOUD" {
		storage, ok := s.ExportStorage.(blob.SignedStore)
		if !ok {
			return empty, domain.ErrExportUnavailable
		}
		ttl := min(remaining, 5*time.Minute)
		link, err := storage.DownloadURL(ctx, key, file.Filename(), domain.LogCSVContentType, ttl)
		if errors.Is(err, fs.ErrNotExist) {
			return empty, domain.ErrExportFile
		}
		if err != nil {
			return empty, domain.ErrExportUnavailable
		}
		return domain.ExportLink{URL: link, Expires: now.Add(ttl)}, nil
	}
	stream, err := s.openCSV(ctx, key)
	if err != nil {
		return empty, err
	}
	_ = stream.Close()
	return file.Signed(s.Auth.Config.SecretKey, now, remaining)
}

type exportStream struct {
	*bufio.Reader
	io.Closer
}

func (s *Service) openCSV(ctx context.Context, key string) (io.ReadCloser, error) {
	if s.ExportStorage == nil {
		return nil, domain.ErrExportUnavailable
	}
	r, _, err := s.ExportStorage.Stream(ctx, key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, domain.ErrExportFile
	}
	if err != nil {
		return nil, domain.ErrExportUnavailable
	}
	reader := bufio.NewReader(r)
	if _, err = reader.Peek(1); err != nil {
		_ = r.Close()
		if errors.Is(err, io.EOF) {
			return nil, domain.ErrExportFile
		}
		return nil, domain.ErrExportUnavailable
	}
	return exportStream{reader, r}, nil
}

func (s *Service) OpenExport(ctx context.Context, f domain.ExportFile, expires, nonce, sign string) (io.ReadCloser, error) {
	now := time.Now().UTC()
	if !f.Valid(s.Auth.Config.SecretKey, expires, nonce, sign, now) {
		return nil, identity.Reject(403, "forbidden", "Invalid request.")
	}
	t, err := s.Apps.GetExport(ctx, domain.Scope{Tenant: f.Tenant}, f.Kind, f.Target, f.Task)
	if err != nil {
		return nil, err
	}
	key, _, err := t.Download(now)
	if err != nil {
		return nil, err
	}
	return s.openCSV(ctx, key)
}
