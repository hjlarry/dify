package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

// ImportPauses is an offline cutover step. Run the read-only pass first,
// with Python stopped before any write pass. Pages are ordered by immutable
// run id and previously installed jobs are skipped on restart.
func (s *Service) ImportPauses(ctx context.Context, apply bool) (int, error) {
	after := ""
	count := 0
	for {
		ids, err := s.Runs.LegacyPauseIDs(ctx, after)
		if err != nil {
			return count, err
		}
		if len(ids) == 0 {
			return count, nil
		}
		for _, id := range ids {
			if err = s.ImportPause(ctx, id, apply); err != nil {
				return count, fmt.Errorf("cannot import paused workflow %s: %w", id, err)
			}
			after = id
			count++
		}
	}
}

func (s *Service) ImportPause(ctx context.Context, id string, apply bool) error {
	forms := s.FormService()
	if forms == nil || forms.Objects == nil {
		return domain.ErrPause
	}
	run, row, graph, err := s.Runs.LegacyPause(ctx, id)
	if err != nil {
		return err
	}
	o := run.Owner
	if !row.Valid(o) {
		return domain.ErrPause
	}
	data, err := forms.Objects.Read(ctx, row.Key, 128<<20)
	if err != nil {
		return err
	}
	var obj struct {
		Version    string `json:"version"`
		Invocation struct {
			Entity struct {
				Origin string `json:"invoke_from"`
				Entry  string `json:"root_node_id"`
				Task   string `json:"task_id"`
				Query  string `json:"query"`
			} `json:"entity"`
		} `json:"generate_entity"`
	}
	if json.Unmarshal(data, &obj) != nil || obj.Version != "1" {
		return domain.ErrPause
	}
	entity := obj.Invocation.Entity
	if run.Task != "" && run.Task != entity.Task {
		return domain.ErrPause
	}
	run.Task = entity.Task
	v := domain.Version{ID: o.Workflow, Tenant: o.Tenant, App: o.App, Mode: o.Mode, Version: run.Version, Type: run.Type, Graph: graph}
	hash := sha256.Sum256(data)
	e := domain.Execution{Owner: o, Task: entity.Task, Definition: v, Origin: entity.Origin, Entry: entity.Entry, Inputs: run.Inputs, Trigger: run.Trigger, Query: entity.Query, Message: run.Message, LegacyDigest: hash[:]}
	if !e.Valid() {
		return domain.ErrPause
	}
	if e.Origin == "service-api" {
		if err = identity.CheckServiceGraph(graph); err != nil {
			return err
		}
	}
	plan, err := s.compile(v, e.Entry)
	if err != nil {
		return err
	}
	tools, err := LoadWorkflowTools(ctx, o.Tenant, plan, s.Cache, s.Providers.Store.WorkflowTool)
	if err != nil {
		return err
	}
	e.Tools = tools.Bindings()
	snap, err := usecase.DecodePauseWithSources(o, row, plan, data, tools.GraphonSource)
	if err != nil {
		return err
	}
	pool, err := engine.CheckpointPool(plan, o.Run, snap.Checkpoint)
	if err != nil {
		return err
	}
	sys := pool.ByPrefix("sys")
	e.Session, _ = sys["user_id"].(string)
	if e.Query == "" {
		e.Query, _ = sys["query"].(string)
	}
	reasons, err := engine.PausedSessions(o.Run, snap.Checkpoint)
	if err != nil {
		return err
	}
	p := domain.Suspension{Pause: row}
	for _, reason := range reasons {
		if reason.InvocationID != reason.SessionID {
			return domain.ErrPause
		}
		f, err := s.Runs.ExecutionForm(ctx, o, reason.SessionID, reason.NodeID)
		if err != nil {
			return err
		}
		p.Forms = append(p.Forms, domain.PendingForm{Record: f})
	}
	if err = s.Runs.CheckPauseForms(ctx, row, p.Forms); err != nil {
		return err
	}
	events, err := usecase.PauseFrames(domain.Job{Execution: e}, run, p.Forms)
	if err != nil || !apply {
		return err
	}
	return s.Runs.InstallLegacy(ctx, e, p, events)
}
