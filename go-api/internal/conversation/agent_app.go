package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/moderation"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type agentGeneration struct {
	domain.Direct
	version             domain.AgentVersion
	soul                run.AgentSoul
	trace, traceSession string
}

func (s *Service) prepareAgent(ctx context.Context, r domain.Request) (agentGeneration, error) {
	var g agentGeneration
	if r.Mode != "agent" || len(r.Override) > 0 || strings.TrimSpace(strings.ReplaceAll(r.Query, "\x00", "")) == "" {
		return g, domain.ErrInvalid
	}
	t, _, err := s.Store.Prepare(ctx, r)
	if err != nil {
		return g, err
	}
	if r.Origin == "debugger" {
		g.version, err = s.Store.AgentDebugVersion(ctx, t, r.AgentDraft)
	} else {
		g.version, err = s.Store.AgentVersion(ctx, t)
	}
	if err != nil {
		return g, usecase.DirectFailure(err)
	}
	g.soul, err = run.ParseAgentSoul(g.version.Config)
	if err != nil {
		return g, domain.ErrConfig
	}
	config, legacy, err := s.Store.ModelConfig(ctx, t, "")
	if err != nil {
		return g, err
	}
	t.ModelConfig = config
	raw, err := domain.AgentFeatures(g.soul, legacy)
	if err != nil {
		return g, err
	}
	g.trace, g.traceSession = r.Trace, r.TraceSession
	g.Direct, err = s.prepareForm(ctx, domain.Direct{Turn: t}, r, raw)
	return g, err
}

func (s *Service) generateAgent(ctx context.Context, r domain.Request, emit usecase.Emit) (usecase.Object, error) {
	if emit == nil {
		return nil, domain.ErrInvalid
	}
	g, err := s.prepareAgent(ctx, r)
	if err != nil {
		return nil, err
	}
	return s.execute(ctx, &g.Turn, r.AutoName, emit, func(ctx context.Context, out *domain.DirectResult, send usecase.Emit) error {
		rule, err := s.Workflows.Moderation(g.Config.Moderation, g.Owner())
		if err != nil {
			return err
		}
		out.Prompts = domain.SavedPrompts("chat", []object{{"role": "user", "content": g.Query}})
		preset, err := rule.Input(ctx, g.Values, g.InputOrder, g.Query)
		if err != nil {
			return err
		}
		if preset != "" {
			out.Answer = preset
			return agentFinal(g.Turn, send, preset)
		}
		e := g.ToolExecution()
		e.Trace, e.TraceSession = g.trace, g.traceSession
		rt, err := s.Workflows.MessageAgent(e, s.Store)
		if err != nil {
			return err
		}
		scope := g.version.Scope(g.Turn)
		session, err := rt.Sessions.Open(ctx, scope)
		if err != nil {
			return err
		}
		if session.Scope != scope || session.Config != g.version.Config || session.Home != g.version.Home {
			return run.ErrAgentBinding
		}
		if err = rt.LoadSkills(ctx, session, &g.soul); err != nil {
			return err
		}
		req := nodes.NativeRequest{Calls: rt.Calls, Session: session, Soul: g.soul, InvokeFrom: g.Origin, Trace: g.traceSession}
		if rt.Resources != nil {
			req.Resources, err = rt.Resources(ctx, engine.Invocation{}, session, g.soul)
			if err != nil {
				return err
			}
		}
		if rt.Tracing != nil {
			req.Tracing = rt.Tracing.PrepareAgent(ctx, scope, session.Agent, rt.TraceSession, 0)
		}
		request, err := req.BuildApp(ctx, rt.Models, nodes.AppPrompt{Query: g.Query, Inputs: g.Values, Files: g.Files, Detail: g.Config.Upload.Image.Detail})
		if err != nil {
			return err
		}
		out.Launch = request.Launch
		history, err := s.Store.Thoughts(ctx, g.Turn, []string{g.Message})
		if err != nil {
			return err
		}
		started, err := rt.Create(ctx, request)
		if err != nil {
			return err
		}
		if started.ID == "" {
			return run.ErrAgentStream
		}
		progress := domain.NewAgentProcess(g.Message, started.ID, history[g.Message])
		progress.Labels = req.Resources.Labels
		stream := agentStream{service: s, turn: g.Turn, rule: rule, send: send, progress: progress, out: out}
		if len(g.soul.Calls) > 0 || g.soul.Temporary {
			stream.files = &domain.FileReply{}
		}
		return stream.consume(ctx, rt, session, started.ID)
	})
}

func agentFinal(t domain.Turn, send usecase.Emit, text string) error {
	if text == "" {
		return nil
	}
	return usecase.Send(send, usecase.Frame(t, "message", object{"answer": text, "from_variable_selector": []string{}}))
}

type agentStream struct {
	service     *Service
	turn        domain.Turn
	rule        moderation.Rule
	send        usecase.Emit
	progress    *domain.AgentProcess
	out         *domain.DirectResult
	files       *domain.FileReply
	visible     strings.Builder
	nextRefresh time.Time
	calls       map[string]run.CallCursor
}

func (a *agentStream) consume(ctx context.Context, rt nodes.NativeRuntime, session run.AgentSession, id string) error {
	var last string
	var terminal run.AgentEvent
	err := rt.Backend.Events(ctx, id, "", func(e run.AgentEvent) error {
		if e.Run != id || terminal.Terminal() {
			return run.ErrAgentStream
		}
		if a.out.Launch != nil && ctx.Err() == nil && !a.rule.HasOutput() {
			if err := a.notifyCalls(ctx, e); err != nil {
				return err
			}
		}
		if e.Terminal() {
			terminal = e
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		last = e.ID
		if a.rule.HasOutput() {
			return nil
		}
		if err := a.record(ctx, e); err != nil {
			return err
		}
		text := e.Delta
		if a.files != nil {
			text = a.files.Push(text)
		}
		return a.delta(ctx, text)
	})
	if !terminal.Terminal() {
		if err == nil {
			err = run.ErrAgentInterrupted
		}
		terminal = stopAgent(ctx, rt.Backend, id, last, err)
	}
	settlement := &domain.AgentSettlement{Session: session, Requested: ctx.Err() != nil}
	a.out.Agent = settlement
	if terminal.Terminal() {
		settlement.Outcome = strings.TrimPrefix(terminal.Type, "run_")
		if raw := terminal.Data["usage"]; raw != nil {
			data, e := json.Marshal(raw)
			if e == nil {
				a.out.Usage, e = provider.ReadUsage(data)
			}
			if e != nil && err == nil {
				err = run.ErrAgentStream
			}
		}
		settlement.State, _ = terminal.Data["session_snapshot"].(object)
		if !a.rule.HasOutput() {
			pending, e := a.progress.Apply(terminal)
			if err == nil {
				err = e
			}
			for len(pending) > 0 && ctx.Err() == nil {
				a.visible.Reset()
				if e = a.service.publishThought(ctx, a.turn, &pending[0], a.send); e != nil {
					if err == nil {
						err = e
					}
					break
				}
				pending = pending[1:]
			}
			settlement.Pending = pending
		}
	}
	if ctx.Err() != nil {
		settlement.Requested = true
		if settlement.Outcome == "succeeded" {
			settlement.StoppedAnswer, _ = domain.AgentAnswer(terminal.Data["output"])
		}
		return context.Cause(ctx)
	}
	if !a.rule.HasOutput() && terminal.Terminal() {
		if a.files != nil && err == nil {
			err = a.delta(ctx, a.files.Finish())
		}
	}
	if err != nil {
		return err
	}
	if terminal.Type != "run_succeeded" {
		return agentFailure(terminal)
	}
	return a.final(ctx, terminal.Data["output"])
}

func (a *agentStream) record(ctx context.Context, e run.AgentEvent) error {
	rows, err := a.progress.Apply(e)
	if err != nil {
		return err
	}
	for i := range rows {
		a.visible.Reset()
		if err = a.service.publishThought(ctx, a.turn, &rows[i], a.send); err != nil {
			return err
		}
	}
	return nil
}

func (a *agentStream) delta(ctx context.Context, text string) error {
	if text == "" {
		return nil
	}
	row := a.progress.Append(text)
	if err := a.service.publishThought(ctx, a.turn, &row, a.send); err != nil {
		return err
	}
	a.visible.WriteString(text)
	return usecase.Delta(a.turn, a.send, text)
}

func (a *agentStream) final(ctx context.Context, raw any) error {
	answer, err := domain.AgentAnswer(raw)
	if err != nil {
		return err
	}
	answer, err = a.rule.Complete(ctx, domain.WithoutTransfers(answer))
	if err != nil {
		return err
	}
	if row, changed := a.progress.Trim(answer); changed {
		if row.Answer == "" {
			err = a.service.Store.DeleteAgentAnswer(ctx, a.turn, row.ID)
		} else {
			err = a.service.publishThought(ctx, a.turn, &row, a.send)
		}
		if err != nil {
			return err
		}
	}
	a.out.Answer = domain.StoredAnswer(answer)
	return agentFinal(a.turn, a.send, domain.RemainingAnswer(a.visible.String(), answer))
}

func stopAgent(ctx context.Context, backend run.AgentBackend, id, last string, cause error) run.AgentEvent {
	clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	reason := "event_stream_failed"
	if ctx.Err() != nil {
		reason = "cancelled_by_user"
	}
	var terminal run.AgentEvent
	if backend.Cancel(clean, id, reason) != nil || errors.Is(cause, run.ErrAgentStream) {
		return terminal
	}
	_ = backend.Events(clean, id, last, func(e run.AgentEvent) error {
		if e.Run != id {
			return run.ErrAgentStream
		}
		if e.Terminal() {
			terminal = e
		}
		return nil
	})
	return terminal
}

func agentFailure(e run.AgentEvent) error {
	if e.Type == "run_cancelled" {
		return run.ErrAgentStream
	}
	if e.Data["error_type"] == nil {
		switch e.Data["reason"] {
		case "InvokeRateLimitError":
			return &provider.PluginError{Kind: "InvokeRateLimitError"}
		case "binding_lost":
			return run.ErrAgentBinding
		}
	}
	return run.ErrAgentStream
}
