package workflow

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (s *Service) DecideCall(ctx context.Context, w domain.CallWork) domain.CallDecision {
	v, err := s.selectCall(ctx, w.Parent, w.Record.Target, w.Pin(), w.Record.Materials)
	if err != nil {
		var denied domain.CallError
		if !errors.As(err, &denied) {
			denied = domain.ErrCallPolicy
		}
		return domain.CallDecision{Denied: denied}
	}
	return domain.CallDecision{Snapshot: v.snapshot, Slots: s.limits().Slots(ctx, w.Parent.Tenant, s.Admission.Cloud, s.Admission.SaaS)}
}

func (s *Service) authorizeCall(ctx context.Context, w domain.CallWork) (callSelection, error) {
	if !w.SubmissionAllowed(time.Now()) {
		return callSelection{}, domain.ErrCallInactive
	}
	return s.selectCall(ctx, w.Parent, w.Record.Target, w.Record.Snapshot, w.Record.Materials)
}

func (s *Service) PrepareCall(ctx context.Context, claimed domain.CallWork) (domain.AgentRunRequest, error) {
	var empty domain.AgentRunRequest
	// All prompt and session data come from the current durable claim.
	w, err := s.Runs.ReadDispatch(ctx, claimed.CallPermit)
	if err != nil {
		return empty, err
	}
	v, err := s.authorizeCall(ctx, w)
	if err != nil {
		return empty, err
	}
	input, err := w.InputValue()
	if err != nil {
		return empty, err
	}
	req, err := s.prepareNative(ctx, w, v, input)
	if err != nil {
		return empty, err
	}
	req.Key = w.AdmissionKey()
	req.Composition.Layers = append(req.Composition.Layers, domain.AgentLayer{Name: "agent_call_child", Config: engine.Fields{"call_id": w.ID, "dispatch_token": w.Token}})
	meta := engine.Fields{"call_id": w.ID, "context_id": w.Record.Context, "root_run_id": w.Parent.Root, "parent_run_id": w.Parent.ID, "snapshot_id": w.Record.Snapshot}
	if v.plan != nil {
		meta["target_kind"] = "temporary"
	}
	req.Metadata["agent_call"] = meta
	if _, err = s.authorizeCall(ctx, w); err == nil {
		var current domain.CallWork
		current, err = s.Runs.ReadDispatch(ctx, w.CallPermit)
		if err == nil && !current.SubmissionAllowed(time.Now()) {
			err = domain.ErrCallInactive
		}
	}
	if err == nil && v.plan != nil {
		err = s.Runs.CheckTemporarySource(ctx, w.CallPermit)
	}
	if err != nil {
		if req.Launch != nil {
			s.CloseCalls(ctx, req.Launch, nil)
		}
		return empty, err
	}
	return req, nil
}

func (s *Service) prepareNative(ctx context.Context, w domain.CallWork, v callSelection, input any) (domain.AgentRunRequest, error) {
	var empty domain.AgentRunRequest
	allocator, ok := s.Runtime.Native.Backend.(domain.AgentAllocator)
	if !ok || s.Knowledge == nil {
		return empty, domain.ErrAgentUnavailable
	}
	var scope domain.AgentScope
	var soul domain.AgentSoul
	origin := w.ChildOrigin()
	if v.plan != nil {
		var err error
		soul, err = v.plan.Soul()
		if err != nil {
			return empty, err
		}
		scope = w.TemporaryScope(v.plan.Snapshot)
		origin = v.plan.Origin
	} else {
		release, err := s.Runs.EnsureCallApp(ctx, w.CallPermit)
		if err != nil {
			return empty, err
		}
		v.release = release
		soul = release.Soul
		scope = w.ChildScope(release.App)
	}
	sessions := usecase.AgentSessions{
		AgentSessionStore: repo.AgentSessions{Pool: s.Runs.Pool, Child: &w.CallPermit},
		Allocator:         allocator,
		Reauthorize:       func(ctx context.Context) error { _, err := s.authorizeCall(ctx, w); return err },
	}
	session, err := sessions.Open(ctx, scope)
	if err != nil {
		return empty, err
	}
	if session.Scope != scope || session.SnapshotID != scope.AppVersion || session.Agent != scope.AppAgent || session.Config != v.release.Config {
		return empty, domain.ErrCallPin
	}
	if note := domain.OutputInstruction(w.Record.Format); v.plan == nil && note != "" {
		base := strings.TrimSpace(soul.Prompt.System)
		if base != "" {
			base += "\n\n"
		}
		soul.Prompt.System = base + note
	}
	e := domain.Execution{Owner: scope.Owner, Origin: origin, Task: w.ID, Message: w.ID}
	f := s.files(domain.Job{Execution: e})
	f.Writer = nil
	f.CallLookup = s.materialLookup(w, v.files)
	rt := s.messageAgent(e, s.agentTools(e, f))
	if v.plan == nil {
		if err = rt.LoadSkills(ctx, session, &soul); err != nil {
			return empty, err
		}
	}
	r := nodes.NativeRequest{Calls: rt.Calls, Child: &w.CallPermit, Session: session, Soul: soul, InvokeFrom: e.Origin}
	r.Resources, err = rt.Resources(ctx, engine.Invocation{}, session, soul)
	if err != nil {
		return empty, err
	}
	if rt.Tracing != nil {
		r.Tracing = rt.Tracing.PrepareChildTrace(ctx, w)
	}
	if v.plan != nil {
		return r.BuildTemporary(ctx, rt.Models, w, v.plan, nodes.AppPrompt{Query: domain.CallTask(input), Files: v.files})
	}
	values, _ := input.(engine.Fields)
	return r.BuildApp(ctx, rt.Models, nodes.AppPrompt{Query: domain.CallTask(input), Inputs: values, Files: v.files})
}

// An application session's default file grants cannot be used to construct
// a delegated prompt. Only explicitly selected and still-live files qualify.
func (s *Service) materialLookup(w domain.CallWork, files []engine.File) func(context.Context, string, string) (knowledge.Upload, error) {
	return func(ctx context.Context, method, id string) (knowledge.Upload, error) {
		for _, f := range files {
			if f.TransferMethod == method && f.RelatedID() == id {
				if _, err := s.Runs.ReadDispatch(ctx, w.CallPermit); err != nil {
					return knowledge.Upload{}, err
				}
				matches, err := s.Runs.CallMaterials(ctx, w.Parent, []string{id}, false)
				if err != nil || len(matches) != 1 || matches[0].File != f {
					return knowledge.Upload{}, domain.ErrMaterialScope
				}
				return knowledge.Upload{ID: id, Tenant: w.Parent.Tenant, Key: matches[0].Key, Name: f.Filename, Media: f.MIMEType, Size: f.Size, Extension: f.Extension, Storage: s.Knowledge.Files.Objects.Kind()}, nil
			}
		}
		return knowledge.Upload{}, domain.ErrMaterialScope
	}
}

// CheckpointCall precedes terminal delivery. A usage observation is
// best-effort and never justifies resubmitting an already observed run.
func (s *Service) CheckpointCall(ctx context.Context, w domain.CallWork, event domain.AgentEvent) error {
	checkpoint := s.Runs.CheckpointChild
	if w.Record.Target.Kind == "temporary" {
		checkpoint = s.Runs.CheckpointTemporary
	}
	if err := checkpoint(ctx, w.CallPermit, event); err != nil {
		return err
	}
	if err := s.Runs.RecordChildUsage(ctx, w.CallPermit, event); err != nil {
		slog.Warn("Agent child usage could not be recorded", "call", w.ID)
	}
	launch, err := s.Runs.NestedLaunch(ctx, w.CallPermit, event.Run)
	if err != nil {
		return err
	}
	if launch != nil {
		saved, _ := event.Data["session_snapshot"].(engine.Fields)
		s.CloseCalls(ctx, launch, saved)
	}
	return nil
}

func (s *Service) CallWorker() (usecase.CallWorker, error) {
	backend, ok := s.Runtime.Native.Backend.(domain.CallBackend)
	if !ok {
		return usecase.CallWorker{}, domain.ErrAgentUnavailable
	}
	limits := s.limits()
	return usecase.CallWorker{Queue: s.Runs, Runtime: s, Backend: backend, External: s.ExternalCalls, Lease: limits.Lease, Retry: limits.Retry}, nil
}
