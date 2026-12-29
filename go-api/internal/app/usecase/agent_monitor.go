package usecase

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/langgenius/dify/go-api/internal/app/domain"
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
