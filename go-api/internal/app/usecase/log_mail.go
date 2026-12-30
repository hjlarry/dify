package usecase

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Service) exportMailAvailable() bool {
	return s.Auth != nil && s.Auth.Mail != nil && s.Auth.Config.ConsoleWebURL != ""
}

func (s *Service) ExportMailState(ctx context.Context, sc domain.Scope, t domain.ExportTask) (string, error) {
	if !s.exportMailAvailable() || t.Account != sc.Account || t.Status == "failed" || t.Status == "canceled" {
		return "", nil
	}
	state, _, err := s.Apps.ChangeExportMail(ctx, t, "get", "")
	return state, err
}

func (s *Service) SetExportMail(ctx context.Context, sc domain.Scope, t domain.ExportTask, enabled bool) (string, error) {
	if t.Account != sc.Account {
		return "", domain.ErrExportMissing
	}
	if !s.exportMailAvailable() {
		return "", identity.Reject(403, "forbidden", "Email notifications are not available.")
	}
	if !enabled {
		state, _, err := s.Apps.ChangeExportMail(ctx, t, "disable", "")
		return state, err
	}
	return s.enqueueExportMail(ctx, t, "enable")
}

func (s *Service) enqueueExportMail(ctx context.Context, t domain.ExportTask, operation string) (string, error) {
	receipt := uuid.NewString()
	token := strings.ReplaceAll(receipt, "-", "")
	state, deadline, err := s.Apps.ChangeExportMail(ctx, t, operation, token)
	if err != nil || deadline == nil {
		return state, err
	}
	sc := domain.Scope{Tenant: t.Tenant, Account: t.Account}
	app, err := s.Apps.ExportTarget(ctx, sc, t.Kind, t.Target)
	if err == nil {
		notice := identity.LogExportNotice{Account: t.Account, AppName: app.MailName, Path: "/log-exports/" + t.Tenant + "/" + t.Kind + "/" + t.Target + "/" + t.ID, Expires: *deadline}
		err = s.Auth.Sessions.QueueAccountMail(ctx, identity.AccountMail{ID: receipt, Export: &notice}, time.Until(*deadline))
	}
	if err != nil {
		// A later request may already own this reservation. The Redis script
		// restores only ours, even after the HTTP caller disconnects.
		done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, _, _ = s.Apps.ChangeExportMail(done, t, "restore", token)
		return "", domain.ErrExportUnavailable
	}
	return state, nil
}
