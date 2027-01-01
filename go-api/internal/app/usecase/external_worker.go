package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"golang.org/x/sync/errgroup"
)

func (s *Service) RunExternalAgents(ctx context.Context, parallelism int, logger *slog.Logger) error {
	cfg := s.Auth.Config.ExternalAgents
	if !cfg.Enabled && !cfg.Drain {
		return nil
	}
	group, work := errgroup.WithContext(ctx)
	limit := domain.ExternalCapacity{WorkspaceConcurrency: cfg.Limits.WorkspaceConcurrency, EndpointConcurrency: cfg.Limits.EndpointConcurrency, QueryDefer: cfg.Limits.QueryDefer, CancelWindow: cfg.Limits.CancelWindow}
	slots := make(chan struct{}, max(1, min(parallelism, cfg.IOConcurrency)))
	// Idle processes make a single bounded poll regardless of I/O parallelism.
	group.Go(func() error {
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-work.Done():
				return work.Err()
			case <-tick.C:
			}
			if s.ExternalDebug != nil {
				if _, err := s.CompleteExternalDebug(work); err != nil && work.Err() == nil {
					logger.Warn("external agent debug result deferred")
				}
			}
			for len(slots) < cap(slots) {
				cmd, err := s.Apps.ClaimExternal(work, time.Now().UTC(), 2*time.Minute, s.Auth.Config.EngineRouteKey == "", limit)
				if err != nil {
					logger.Warn("external agent command queue unavailable")
					break
				}
				if cmd == nil {
					break
				}
				slots <- struct{}{}
				group.Go(func() error {
					defer func() { <-slots }()
					if err := s.ExecuteExternal(work, cmd); err != nil && work.Err() == nil {
						logger.Warn("external agent result pending reconciliation", "invocation", cmd.Run.ID)
					}
					return nil
				})
			}
		}
	})
	if s.ExternalExporter != nil {
		group.Go(func() error {
			for {
				sent, err := s.DeliverExternalTrace(work)
				if work.Err() != nil {
					return work.Err()
				}
				if err != nil {
					logger.Warn("external trace delivery deferred")
				}
				if !sent || err != nil {
					select {
					case <-work.Done():
						return work.Err()
					case <-time.After(2 * time.Second):
					}
				}
			}
		})
	}
	if s.Auth.Config.EngineRouteKey == "" {
		group.Go(func() error {
			tick := time.NewTicker(time.Minute)
			defer tick.Stop()
			for {
				if err := s.MaintainExternal(work); err != nil && work.Err() == nil {
					logger.Warn("external agent cleanup deferred")
				}
				select {
				case <-work.Done():
					return work.Err()
				case <-tick.C:
				}
			}
		})
	}
	return group.Wait()
}

func (s *Service) MaintainExternal(ctx context.Context) error {
	files, err := s.Apps.CleanupExternal(ctx, time.Now().UTC(), 100)
	if err != nil {
		return err
	}
	for _, f := range files {
		if !strings.HasPrefix(f.Key, "upload_files/"+f.Tenant+"/") || strings.Contains(f.Key, "..") {
			continue
		}
		if err = s.PackageStorage.Remove(ctx, f.Key); err != nil {
			continue
		}
		if err = s.Apps.DiscardExternalFile(ctx, f); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) exchangeExternal(ctx context.Context, c *domain.ExternalCommand) (domain.ExternalReceipt, error) {
	v := c.Run
	var empty domain.ExternalReceipt
	if v.Owner.Origin == "agent_call" && (c.Kind == "dispatch" || c.SupplementSequence != 0) {
		if s.ExternalCallGrant == nil {
			return empty, domain.ErrForbidden
		}
		if _, err := s.ExternalCallGrant(ctx, v.ID); err != nil {
			return empty, domain.ErrForbidden
		}
	}
	conn, err := s.Apps.RuntimeConnection(ctx, v.Scope(), v.Revision)
	if err != nil {
		return empty, err
	}
	if conn.Profile != domain.ExternalProfile {
		return empty, domain.ErrExternalInput
	}
	var token string
	if conn.AuthType == "bearer" {
		cred, err := s.Apps.ExternalSecret(ctx, v.Scope(), v.Revision, "", true)
		if err != nil {
			return empty, err
		}
		token = cred.Plain
	} else if conn.AuthType != "none" {
		return empty, domain.ErrExternalInput
	}
	request := domain.ExternalExchange{AgentCall: v.Owner.Origin == "agent_call", Operation: c.Kind, Message: v.Message, Task: v.Task, Context: v.Context, Trace: v.Tracing}
	if c.Kind == "dispatch" {
		request.Parts, err = s.externalInputParts(ctx, v, conn)
		if err != nil {
			return empty, err
		}
		request.Context = v.Carried
	} else if c.SupplementSequence != 0 {
		request.Operation = "dispatch"
		request.Message = fmt.Sprintf("%s:%d", v.ID, c.SupplementSequence)
		request.Parts = []map[string]any{{"text": c.Supplement, "mediaType": "text/plain"}}
	}
	limits := s.Auth.Config.ExternalAgents.Limits
	timeout := limits.Timeout
	if c.Kind == "dispatch" && conn.Capabilities["streaming"] == true {
		timeout = min(timeout, limits.SSEWindow)
	}
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	if !c.Background && v.Logical.Before(deadline) {
		deadline = v.Logical
	}
	if v.CancelUntil != nil && !c.Background && v.CancelUntil.Before(deadline) {
		deadline = *v.CancelUntil
	}
	if !time.Now().Before(deadline) {
		return empty, domain.ErrExternalTest
	}
	requestCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	c.TraceInputs = v.TraceInputs(token)
	return s.ExternalGateway.Exchange(requestCtx, conn, token, request)
}

func (s *Service) externalPoll(c *domain.ExternalCommand, now time.Time) {
	v := c.Run
	cfg := s.Auth.Config.ExternalAgents
	if v.Task == "" {
		return
	}
	if v.State != "waiting" {
		switch v.Remote {
		case "completed", "failed", "rejected", "canceled":
			return
		}
		if v.Track == nil {
			until := now.Add(time.Duration(cfg.Limits.Tracking) * time.Second)
			v.Track = &until
		}
		if !now.Before(*v.Track) || v.Queries >= cfg.Limits.MaxQueries || v.Blocked {
			return
		}
		c.Background, c.Next = true, "poll"
		c.Due = now.Add(time.Duration(min(cfg.BackgroundInitial<<min(v.Queries, 8), cfg.BackgroundMax)) * time.Second)
		return
	}
	c.Next, c.Due = "poll", now.Add(time.Duration(cfg.Limits.Poll)*time.Second)
	if v.Cancel == "requested" && !v.CancelStarted {
		c.Next, c.Due = "cancel", now
	}
	deadline := v.Wait
	if v.CancelUntil != nil {
		deadline = v.CancelUntil
	}
	if deadline != nil && deadline.Before(c.Due) {
		c.Due = *deadline
	}
	if v.Logical.Before(c.Due) {
		c.Due = v.Logical
	}
}

func (s *Service) expireExternal(c *domain.ExternalCommand, now time.Time) bool {
	v := c.Run
	if !v.Logical.After(now) {
		v.End(now, "ended", "logical_deadline_exceeded", "Workflow execution budget was exhausted.")
	} else if v.Cancel == "requested" {
		if v.CancelUntil == nil || now.Before(*v.CancelUntil) {
			return false
		}
		v.Cancel = "unconfirmed"
		v.End(now, "ended", "cancellation_unconfirmed", "The external task may still be running.")
	} else if v.Wait != nil && !now.Before(*v.Wait) {
		if v.Policy.Timeout == "end_waiting" || v.Task == "" {
			v.End(now, "ended", "external_wait_timeout", "The external agent wait limit was reached.")
		} else {
			deadline := now.Add(time.Duration(s.Auth.Config.ExternalAgents.Limits.CancelWindow) * time.Second)
			if v.Logical.Before(deadline) {
				deadline = v.Logical
			}
			v.Cancel, v.CancelTrigger, v.CancelUntil = "requested", "timeout", &deadline
		}
	} else {
		return false
	}
	s.externalPoll(c, now)
	return true
}

func (s *Service) externalWireFailure(c *domain.ExternalCommand, now time.Time, err error) {
	v := c.Run
	var wire *domain.ExternalWireError
	if !errors.As(err, &wire) {
		wire = &domain.ExternalWireError{Code: "external_request_failed"}
	}
	if c.SupplementSequence != 0 {
		// The task remains queryable after an ambiguous answer. Never
		// reclaim or repeat the supplement on a later worker turn.
		v.ObservationError = wire.Code
		s.externalPoll(c, now)
		return
	}
	if c.Kind == "dispatch" {
		v.Submission, v.Issue = "rejected", wire.Issue
		if wire.Uncertain {
			v.Submission = "submission_unknown"
		}
		v.End(now, "failed", wire.Code, "The external request could not be confirmed.")
		return
	}
	if c.Background {
		v.ObservationError = wire.Code
		if !wire.Retryable {
			v.Blocked = true
		}
	} else if c.Kind == "cancel" {
		switch wire.Code {
		case "cancellation_rejected":
			v.Cancel = "rejected"
		case "cancellation_unsupported":
			v.Cancel = "unsupported"
		case "authentication_failed", "permission_denied", "credential_unavailable", "invalid_credential":
			v.Cancel, v.Blocked, v.ObservationError = "unconfirmed", true, wire.Code
		default:
			// An ambiguous response can still be settled by GetTask. The
			// persisted CancelStarted fence prevents a second cancel POST.
			v.ObservationError = wire.Code
			if !s.expireExternal(c, now) {
				s.externalPoll(c, now)
			}
			return
		}
		v.End(now, "ended", wire.Code, "The external task may still be running.")
	} else if !wire.Retryable {
		v.Blocked = true
		v.End(now, "failed", wire.Code, "The external task could not be queried.")
	}
	s.externalPoll(c, now)
}

func (s *Service) acceptExternal(ctx context.Context, c *domain.ExternalCommand, receipt domain.ExternalReceipt, now time.Time) {
	v := c.Run
	if v.Task != "" && v.Task != receipt.Task || receipt.Context != "" && (v.Context != "" && v.Context != receipt.Context || v.Carried != "" && v.Carried != receipt.Context) {
		s.externalWireFailure(c, now, &domain.ExternalWireError{Code: "response_correlation_error", Uncertain: true})
		return
	}
	c.Receipt = &receipt
	if v.Tracing {
		for _, carrier := range receipt.Trace[:min(len(receipt.Trace), domain.ExternalTraceMaxSteps)] {
			c.Observations = append(c.Observations, carrier.Normalize())
		}
	}
	if v.Owner.Origin == "agent_call" && receipt.OutputError == "" {
		v.ApplyCallReceipt(receipt)
	}
	v.Submission, v.Remote, v.Task = "accepted", receipt.State, receipt.Task
	if receipt.Context != "" {
		v.Context = receipt.Context
	}
	if c.Kind == "cancel" {
		v.CancelSent = true
	}
	if c.Background {
		if v.Remote == "canceled" && v.Cancel != "none" {
			v.Cancel = "confirmed"
		}
		s.externalPoll(c, now)
		return
	}
	if (v.Cancel == "requested" || v.Policy.Timeout == "end_waiting" || !v.Logical.After(now)) && s.expireExternal(c, now) {
		return
	}
	switch v.Remote {
	case "completed":
		if receipt.OutputError != "" {
			v.Outputs = nil
			v.End(now, "failed", receipt.OutputError, "The response did not match the declared outputs.")
			return
		}
		if v.Owner.Origin == "agent_call" {
			if code := s.stageExternalCallFiles(ctx, c); code != "" {
				v.End(now, "failed", code, "The Agent file could not be delivered.")
				return
			}
			v.End(now, "succeeded", "", "")
			return
		}
		result, err := s.externalOutputs(ctx, v, receipt)
		if err != nil {
			code := "output_validation_failed"
			var wire *domain.ExternalWireError
			switch {
			case errors.Is(err, domain.ErrExternalAmbiguous):
				code = "ambiguous_output"
			case errors.Is(err, domain.ErrExternalPageClosed), errors.Is(err, domain.ErrExternalGone):
				code = "file_scope_expired"
			case errors.As(err, &wire):
				code = wire.Code
			}
			v.End(now, "failed", code, "The response did not match the declared outputs.")
		} else {
			v.Outputs = result
			v.End(now, "succeeded", "", "")
		}
	case "failed", "rejected":
		v.End(now, "failed", "external_task_"+v.Remote, "The external task did not succeed.")
	case "canceled":
		retryAt := now.Add(time.Duration(v.Policy.Interval) * time.Second)
		if v.Cancel == "requested" && v.CancelTrigger == "timeout" && v.Policy.Timeout == "cancel_and_retry" && v.Sequence < v.Policy.Retries && retryAt.Before(v.Logical) {
			v.End(now, "retry_pending", "", "")
			c.Next, c.Due = "retry", retryAt
		} else {
			v.End(now, "ended", "external_task_canceled", "The agent confirmed cancellation. Actions already taken are not undone.")
		}
		v.Cancel = "confirmed"
		if v.Owner.Origin == "agent_call" {
			v.End(now, "stopped", "", "")
		}
	case "input_required", "auth_required":
		v.End(now, "ended", "external_task_"+v.Remote, "The external task requires interaction.")
		s.externalPoll(c, now)
	default:
		s.externalPoll(c, now)
	}
}

func (s *Service) ExecuteExternal(ctx context.Context, c *domain.ExternalCommand) error {
	v := c.Run
	now := time.Now().UTC()
	switch {
	case c.Kind == "retry" && v.State == "retry_pending":
		if v.Cancel == "confirmed" && v.CancelTrigger == "timeout" && now.Before(v.Logical) {
			c.Retry = &domain.ExternalRun{
				ID: uuid.NewString(), Message: uuid.NewString(), RetryOf: v.ID, Sequence: v.Sequence + 1, Owner: v.Owner, Agent: v.Agent, Caller: v.Caller, Identity: v.Identity,
				Parts: v.Parts, Fields: v.Fields, Policy: v.Policy, Generation: v.Generation, Job: maps.Clone(v.Job), Asset: v.Asset, Tracing: v.Tracing, Revision: v.Revision,
				Started: now, Logical: v.Logical, State: "waiting", Submission: "prepared", Remote: "unknown", Cancel: "none",
			}
			v.State = "ended"
		} else {
			v.End(now, "ended", "logical_deadline_exceeded", "Workflow execution budget was exhausted.")
		}
	case v.State != "waiting" && !c.Background:
	case c.Background && (v.Track != nil && !v.Track.After(now) || v.Blocked || v.Queries >= s.Auth.Config.ExternalAgents.Limits.MaxQueries):
	case !c.Background && s.expireExternal(c, now):
	case c.Kind == "deadline" || c.Kind == "wake":
		s.externalPoll(c, now)
	default:
		if c.Background {
			v.Queries++
		}
		receipt, err := s.exchangeExternal(ctx, c)
		if err != nil {
			s.externalWireFailure(c, time.Now().UTC(), err)
		} else {
			s.acceptExternal(ctx, c, receipt, time.Now().UTC())
		}
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.Apps.FinishExternal(finish, c)
}
