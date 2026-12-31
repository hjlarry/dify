package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type respond func(context.Context, *domain.DirectResult, usecase.Emit) error

func messageScope(c domain.Caller) telemetry.Scope {
	return telemetry.Scope{Tenant: c.Tenant, App: c.App}
}

func messageOperation(t *domain.Turn, started time.Time) telemetry.Operation {
	return telemetry.Operation{Scope: messageScope(t.Caller), Mode: t.Mode, Origin: t.Origin, Message: t.Message, Conversation: t.Conversation, Trace: t.Trace, Started: started}
}

func (s *Service) traceModeration(ctx context.Context, t *domain.Turn, preset string, started time.Time) {
	s.Workflows.Telemetry.Activity(ctx, "moderation", messageOperation(t, started))
	s.Store.Events.Moderation(ctx, messageScope(t.Caller), t.Message, t.Trace, t.Query, preset)
}

// Generate resolves the model before creating a message. Provider reads and
// generation happen outside admission and finalization transactions.
func (s *Service) Generate(ctx context.Context, r domain.Request, emit usecase.Emit) (usecase.Object, error) {
	if r.Mode == "agent" {
		return s.generateAgent(ctx, r, emit)
	}
	d, err := s.PrepareDirect(ctx, r)
	if err != nil {
		return nil, err
	}
	g, err := s.bind(ctx, d)
	if err != nil {
		return nil, usecase.DirectFailure(err)
	}
	return s.execute(ctx, &g.Turn, r.AutoName, emit, func(ctx context.Context, out *domain.DirectResult, send usecase.Emit) error {
		rule, err := s.Workflows.Moderation(g.Config.Moderation, g.Owner())
		if err != nil {
			return err
		}
		checked := time.Now()
		preset, err := rule.Input(ctx, g.Values, g.InputOrder, g.Query)
		if err != nil {
			return err
		}
		if rule.HasInput() {
			s.traceModeration(ctx, &g.Turn, preset, checked)
		}
		if preset != "" {
			out.Answer = preset
			return usecase.Delta(g.Turn, send, preset)
		}
		a := &answer{turn: g.Turn, rule: rule, gate: rule.Stream(""), send: send}
		if g.Mode == "agent-chat" {
			return a.finish(ctx, out, s.runClassic(ctx, g, out, a))
		}
		retrieved, err := s.retrieve(ctx, &g, out)
		if err != nil {
			return err
		}
		req, err := s.prompt(ctx, g, retrieved, send != nil)
		if err != nil {
			return err
		}
		out.Prompts = domain.SavedPrompts(g.mode, req.Messages)
		return a.finish(ctx, out, s.invoke(ctx, req, out, a))
	})
}

func (s *Service) invoke(ctx context.Context, req provider.LLMRequest, out *domain.DirectResult, a *answer) error {
	return s.Workflows.Client.InvokeLLM(ctx, req, func(chunk provider.Chunk) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if chunk.Delta.Usage != nil {
			raw, err := json.Marshal(chunk.Delta.Usage)
			if err != nil {
				return err
			}
			u, err := provider.ReadUsage(raw)
			if err != nil {
				return err
			}
			out.Usage = u
		}
		return a.append(ctx, chunk.Text())
	})
}

func (s *Service) execute(ctx context.Context, t *domain.Turn, auto bool, emit usecase.Emit, generate respond) (usecase.Object, error) {
	if err := s.Store.AdmitDirect(ctx, t, s.Workflows.Admission.MaxActive); err != nil {
		return nil, err
	}
	if auto && t.Fresh && t.Origin != "debugger" {
		s.AutoName(*t)
	}
	start := time.Now()
	result := domain.DirectResult{Usage: provider.EmptyUsage()}
	tracer := s.Workflows.Admission.Tracing
	managed := tracer != nil && t.Mode == "agent"
	op := messageOperation(t, start)
	op.SkipApplication = managed
	ctx, span := s.Workflows.Telemetry.Start(ctx, "chat.generate", op)
	err := s.supervise(ctx, *t, &result, emit, generate)
	if result.Agent == nil || result.Usage.Latency <= 0 {
		result.Usage.Latency = time.Since(start).Seconds()
	}
	if err != nil && !errors.Is(err, run.ErrStopped) {
		result.Failure = usecase.DirectFailure(err).Message
	}
	// Release even after a dropped connection. The commit still rechecks the
	// owning app, conversation, task lease and message before consuming it.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	reply, commitErr := s.Store.FinishDirect(finish, *t, result)
	status := "succeeded"
	switch {
	case commitErr != nil:
		status = "failed"
	case errors.Is(err, run.ErrStopped):
		status = "stopped"
	case err != nil || reply.Status == "error":
		status = "failed"
	}
	span.End(telemetry.Outcome{Status: status, Input: result.Usage.Prompt, Output: result.Usage.Completion, Total: result.Usage.Total})
	if commitErr == nil && t.Mode != "agent" {
		s.Store.Events.Message(finish, messageScope(t.Caller), t.Message, t.Trace)
	}
	if result.Launch != nil {
		var saved map[string]any
		if x := result.Agent; commitErr == nil && x != nil && x.Saved {
			saved = x.State
		}
		s.Workflows.CloseCalls(ctx, result.Launch, saved)
	}
	if managed && commitErr == nil {
		outcome, answer := status, reply.Answer
		if x := result.Agent; x != nil && (x.Requested || status == "stopped" || x.Outcome == "cancelled") {
			outcome = x.Outcome
			if x.Requested && outcome == "succeeded" {
				answer = x.StoppedAnswer
			}
		}
		// An unconfirmed stop is not a terminal. Reconcile it separately.
		if outcome != "" && outcome != "stopped" {
			tracer.CompleteMessage(finish, t.Owner(), t.Message, outcome, answer)
		}
	}
	if commitErr != nil {
		err = commitErr
	} else if reply.Status == "normal" {
		err = nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var cards []object
	if err == nil && emit != nil && result.Launch != nil {
		files, e := s.replyFiles(ctx, t.Caller, t.Conversation, []string{t.Message}, true)
		if e != nil {
			return nil, e
		}
		cards = files[t.Message]
	}
	return usecase.DirectEnd(*t, reply, cards, err, emit)
}

func (s *Service) supervise(parent context.Context, t domain.Turn, result *domain.DirectResult, emit usecase.Emit, runModel respond) error {
	ctx, cancel := context.WithCancelCause(parent)
	stop := context.AfterFunc(s.ctx, func() { cancel(context.Canceled) })
	defer stop()
	var send usecase.Emit
	if emit != nil {
		var mu sync.Mutex
		send = func(kind string, data json.RawMessage) error {
			mu.Lock()
			defer mu.Unlock()
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			err := emit(kind, data)
			if err != nil {
				cancel(err)
			}
			return err
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		renewed, ping := time.Now(), time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				renew := now.Sub(renewed) >= 15*time.Second
				check, release := context.WithTimeout(ctx, 5*time.Second)
				stopped, err := s.Store.TaskStopped(check, t, renew)
				release()
				if err != nil {
					cancel(err)
					return
				}
				if stopped {
					cancel(run.ErrStopped)
					return
				}
				if renew {
					renewed = now
				}
				if send != nil && now.Sub(ping) >= 10*time.Second {
					if err = send("ping", nil); err != nil {
						return
					}
					ping = now
				}
			}
		}
	}()
	defer func() { cancel(nil); <-done }()
	err := runModel(ctx, result, send)
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}
