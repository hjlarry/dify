package usecase

import (
	"context"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) QueueExternalCall(ctx context.Context, w run.CallWork) error {
	if s.ExternalCallGrant == nil || !s.Auth.Config.ExternalAgents.Enabled {
		return run.ErrTargetForbidden
	}
	rootApp, err := s.ExternalCallGrant(ctx, w.ID)
	if err != nil {
		return err
	}
	v, err := domain.NewExternalCall(w, s.Auth.Config.ExternalAgents.Limits.Tracking)
	if err != nil {
		return err
	}
	return s.Apps.QueueExternalCall(ctx, w, v, rootApp)
}

func (s *Service) ObserveExternalCall(ctx context.Context, w run.CallWork, stop bool) (run.ExternalCallEvent, error) {
	var event run.ExternalCallEvent
	r, p := w.Record, w.Parent
	if r.Target.Kind != "external" || r.Execution != w.ID || r.ID != w.ID || w.Token == "" {
		return event, run.ErrCallUnavailable
	}
	sc := domain.Scope{Tenant: p.Tenant, App: p.App, Account: p.User, Agent: r.Target.ID}
	v, _, err := s.Apps.ReadExternal(ctx, sc, w.ID, "agent_call")
	if err != nil {
		return event, err
	}
	if v.ID != w.ID || v.Scope() != sc || v.Identity.ID != p.ID || v.Identity.Frame != r.Context || v.Revision != r.Snapshot || v.Owner.Role != p.StoredRole() {
		return event, run.ErrCallUnavailable
	}
	if stop && v.State == "waiting" {
		return event, s.Apps.CancelExternal(ctx, sc, v.ID, "agent_call", "parent_stop", s.Auth.Config.ExternalAgents.Limits.CancelWindow)
	}
	terminal := run.CallTerminal{Reason: v.Error, State: v.Remote, Output: v.Outputs["result"]}
	state := v.CallState()
	switch state {
	case "working", "input-required", "auth-required":
		return v.CallPosts()
	case "canceled":
		terminal.Status, terminal.Source = "stopped", "a2a_task_state"
		if v.Submission == "rejected" {
			terminal.Source = "local_before_send"
		}
	case "completed":
		terminal.Status = "succeeded"
	case "failed":
		terminal.Status = "failed"
	default:
		event.Unknown = "external_outcome_unknown"
		if v.Submission == "submission_unknown" {
			event.Unknown = "external_submission_unknown"
		}
	}
	if terminal.Status != "" {
		terminal.Key = fmt.Sprintf("external:%d:%s", v.Version, state)
		event.Terminal = &terminal
	}
	return event, nil
}
