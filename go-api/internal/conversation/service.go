package conversation

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/app/moderation"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/repo"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type Service struct {
	ConfigSkills ConfigSkills
	Store        repo.Store
	Jobs         repo.OpenJobs
	Workflows    *workflow.Service
	ctx          context.Context
	cancel       context.CancelFunc
	titles       errgroup.Group
}

func New(pool *pgxpool.Pool, w *workflow.Service) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{Store: repo.Store{Pool: pool}, Workflows: w, ctx: ctx, cancel: cancel}
	s.titles.SetLimit(8)
	return s
}

func (s *Service) Close() {
	s.cancel()
	_ = s.titles.Wait()
}

func (s *Service) Chatflow(ctx context.Context, r domain.Request) (domain.Turn, error) {
	if r.Mode != "advanced-chat" || s.Workflows == nil {
		return domain.Turn{}, domain.ErrInvalid
	}
	t, _, err := s.Store.Prepare(ctx, r)
	if err != nil {
		return domain.Turn{}, err
	}
	e, err := s.Workflows.Build(ctx, workflow.Request{
		Connections: r.Connections, FreshConversation: t.Fresh,
		Target: run.Target{Principal: r.Principal, Workflow: r.Workflow, Draft: r.Origin == "debugger"},
		Run:    r.JobRun, ExpectedGraph: r.ExpectedGraph, Origin: r.Origin, Session: r.Session, Conversation: t.Conversation, Message: t.Message, Task: t.Task, Round: t.Round,
		Inputs: r.Inputs, Files: r.Files, Query: t.Query, Trace: r.Trace, TraceSession: r.TraceSession,
	})
	if err != nil {
		return domain.Turn{}, err
	}
	if err = t.BindExecution(e); err != nil {
		return domain.Turn{}, err
	}
	rule, err := s.Workflows.ChatModeration(e.Definition.Features, e.Owner)
	if err != nil {
		return domain.Turn{}, usecase.DirectFailure(err)
	}
	checked := time.Now()
	if rule.HasInput() {
		var inputs map[string]any
		if err = json.Unmarshal(t.Inputs, &inputs); err != nil {
			return domain.Turn{}, domain.ErrInvalid
		}
		t.Preset, err = rule.Input(ctx, inputs, e.InputOrder, t.Query)
		if err != nil {
			return domain.Turn{}, usecase.DirectFailure(err)
		}
		if t.Preset != "" {
			t.Run = ""
			if err = s.Store.SavePreset(ctx, &t, e.Owner.Workflow); err != nil {
				return domain.Turn{}, err
			}
			s.traceModeration(ctx, &t, t.Preset, checked)
			_, span := s.Workflows.Telemetry.Start(ctx, "chat.generate", messageOperation(&t, checked))
			span.End(telemetry.Outcome{Status: "succeeded"})
			s.Store.Events.Message(ctx, messageScope(t.Caller), t.Message, t.Trace)
			return t, nil
		}
	}
	a := s.Workflows.Admission
	a.Store = s.Workflows.Runs.WithMessage(func(ctx context.Context, q *sqlc.Queries) error { return repo.Begin(ctx, q, &t) })
	if err = a.Schedule(ctx, e); err != nil {
		return domain.Turn{}, err
	}
	if rule.HasInput() {
		s.traceModeration(ctx, &t, t.Preset, checked)
	}
	return t, nil
}

// FollowChatflow only holds a reader. Cancellation of an HTTP connection
// must not stop or dispatch the workflow. Only the stop endpoint can do so.
func (s *Service) FollowChatflow(ctx context.Context, t domain.Turn, emit usecase.Emit) (usecase.Object, error) {
	if t.Preset != "" && t.Run == "" {
		if err := usecase.Delta(t, emit, t.Preset); err != nil {
			return nil, err
		}
		return usecase.DirectEnd(t, run.Reply{ID: t.Message, Conversation: t.Conversation, Answer: t.Preset, Created: t.Created}, nil, nil, emit)
	}
	sub := execution.Subscription{Reader: s.Workflows, Principal: t.Principal, ID: t.Run, Origin: t.Origin}
	if emit != nil {
		sub.Chat = &run.Reply{ID: t.Message, Conversation: t.Conversation, Created: t.Created}
	} else {
		sub.Idle = 24 * time.Hour
	}
	var last run.StreamEvent
	err := sub.Follow(ctx, 0, nil, func(ev run.StreamEvent) error {
		last = ev
		if emit != nil {
			return emit(ev.Kind, ev.Body)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if last.Kind == "workflow_paused" && emit != nil {
		return nil, nil
	}
	if last.Kind != "workflow_finished" && last.Kind != "workflow_paused" {
		return nil, run.ErrRunConflict
	}
	m, err := s.Workflows.Runs.ChatReply(ctx, t.Principal, t.Run)
	if err != nil {
		return nil, err
	}
	if m.ID != t.Message || m.Conversation != t.Conversation {
		return nil, domain.ErrMessage
	}
	if m.Status == "error" {
		failure := identity.Reject(400, "invalid_param", m.Error)
		if m.Error == "Run failed: "+moderation.ErrUnavailable.Error() {
			failure = usecase.DirectFailure(moderation.ErrUnavailable)
		}
		if emit == nil {
			return nil, failure
		}
		b, err := json.Marshal(usecase.Object{"event": "error", "conversation_id": m.Conversation, "message_id": m.ID, "created_at": m.Created.Unix(), "code": failure.Code, "status": failure.Status, "message": failure.Message})
		if err != nil {
			return nil, err
		}
		return nil, emit("error", b)
	}
	body, err := usecase.ReplyFrame(t, m, last, emit != nil)
	if err != nil || emit == nil {
		return body, err
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return nil, emit("message_end", b)
}

func (s *Service) StopTask(ctx context.Context, c domain.Caller, task string) error {
	return s.Store.StopTask(ctx, c, task, s.Workflows.Runs.CloseAgentTask)
}

func (s *Service) DeleteConversation(ctx context.Context, c domain.Caller, id string) error {
	return s.Store.Delete(ctx, c, id, s.Workflows.Runs.CloseConversationCalls)
}
