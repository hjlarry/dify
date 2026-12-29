package usecase

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Service) MonitorAgent(ctx context.Context, sc domain.Scope, scene string) (domain.Scope, error) {
	if err := s.AgentAccess(ctx, sc, scene, scene == "agent_log_manage"); err != nil {
		return sc, err
	}
	app, err := s.Apps.AgentRuntimeApplication(ctx, sc.Tenant, sc.Agent)
	sc.App = app
	return sc, err
}

func (s *Service) VisibleCallers(ctx context.Context, sc domain.Scope) ([]domain.LogIdentity, error) {
	var f domain.Filter
	if _, err := s.AgentVisibility(ctx, sc, &f); err != nil {
		// Loss of label visibility must never broaden a caller filter.
		return nil, nil
	}
	return s.Apps.AgentLogCallers(ctx, sc, f)
}

func (s *Service) CallerSourceID(sc domain.Scope, caller string) string {
	mac := hmac.New(sha256.New, []byte(s.Auth.Config.SecretKey))
	mac.Write([]byte("agent-log-caller:" + sc.Tenant + ":" + sc.Agent + ":" + caller))
	return "caller:" + hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) monitorDates(ctx context.Context, sc domain.Scope, start, end string) (domain.StatisticRange, error) {
	dates, err := s.statisticDates(ctx, sc.Account, start, end)
	var rejection *identity.Rejection
	if errors.As(err, &rejection) && rejection.Code == "invalid_param" {
		err = identity.Reject(400, "bad_request", rejection.Message)
	}
	return dates, err
}

func (s *Service) AgentStatistics(ctx context.Context, sc domain.Scope, source, start, end string) (domain.View, error) {
	sc, err := s.MonitorAgent(ctx, sc, "agent_monitor")
	if err != nil {
		return nil, err
	}
	dates, err := s.monitorDates(ctx, sc, start, end)
	if err != nil {
		return nil, err
	}
	f, err := domain.ParseLogSource(source)
	if err != nil {
		return nil, err
	}
	if f.Caller != "" {
		callers, err := s.VisibleCallers(ctx, sc)
		if err != nil {
			return nil, err
		}
		for _, caller := range callers {
			if s.CallerSourceID(sc, caller.ID) == f.Caller {
				f.Callers = append(f.Callers, caller.ID)
			}
		}
	}
	rows, err := s.Apps.AgentStatistics(ctx, sc, f, dates)
	if err != nil {
		return nil, err
	}
	return domain.AgentStatistics(source, rows), nil
}

func (s *Service) AgentLogSelection(ctx context.Context, sc domain.Scope, q domain.LogQuery) (domain.LogSelection, error) {
	dates, err := s.monitorDates(ctx, sc, q.Start, q.End)
	if err != nil {
		return domain.LogSelection{}, err
	}
	identities, err := s.VisibleCallers(ctx, sc)
	if err != nil {
		return domain.LogSelection{}, err
	}
	visible, keys := map[string]domain.LogIdentity{}, map[string]string{}
	for _, identity := range identities {
		visible[identity.ID] = identity
		keys[s.CallerSourceID(sc, identity.ID)] = identity.ID
	}
	f, err := q.Select(sc.App, dates, keys)
	f.Visible = visible
	return f, err
}

func (s *Service) ChatLogDates(ctx context.Context, sc domain.Scope, start, end string) (domain.StatisticRange, error) {
	dates, err := s.statisticDates(ctx, sc.Account, start, end)
	if err == nil && !dates.End.IsZero() {
		// The Console includes the full final minute. The database uses an exclusive bound.
		dates.End = dates.End.Add(time.Minute)
	}
	return dates, err
}
