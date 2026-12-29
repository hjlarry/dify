package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/repo"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// A job is a handle to an owned run, not a second worker. Every HTTP
// request can reconstruct the view independently after an API restart.
type OpenJob struct {
	service   *Service
	principal run.Principal
	row       repo.StoredJob
}
type JobView struct {
	ID           string          `json:"id"`
	Status       string          `json:"status"`
	Run          string          `json:"run_id"`
	Message      *string         `json:"message_id"`
	Conversation *string         `json:"conversation_id"`
	Answer       *string         `json:"answer"`
	Outputs      json.RawMessage `json:"outputs"`
	Error        *string         `json:"error"`
	Op           string          `json:"-"`
	Form         *run.FormRecord `json:"-"`
	Draft        bool            `json:"-"`
}

func (s *Service) BeginJob(ctx context.Context, c domain.Caller, op, key, follow string) (*OpenJob, bool, error) {
	candidate, err := domain.NewOpenJob(c, op, key, follow)
	if err != nil {
		return nil, false, err
	}
	row, fresh, err := s.Jobs.Claim(ctx, c.Principal, candidate)
	if err != nil {
		return nil, false, err
	}
	return &OpenJob{service: s, principal: c.Principal, row: row}, fresh, nil
}
func (s *Service) FindJob(ctx context.Context, p run.Principal, id string) (*OpenJob, error) {
	row, err := s.Jobs.Get(ctx, p, id)
	if err != nil {
		return nil, err
	}
	return &OpenJob{service: s, principal: p, row: row}, nil
}
func (j *OpenJob) RunID() string { return j.row.Run }

func (j *OpenJob) Discard(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	return j.service.Jobs.Discard(ctx, j.row)
}

func (j *OpenJob) Attach(ctx context.Context, task, message, conversation string, preset bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := j.service.Jobs.Attach(ctx, j.row, task, message, conversation); err != nil {
		return err
	}
	if preset {
		_, err := j.service.Jobs.Settle(ctx, j.row, domain.JobEnding{Status: "succeeded"})
		return err
	}
	return nil
}

// A wait holds neither a DB connection nor the uploaded files. A pending
// stop can arrive between reservation and the transaction that creates the run.
func (j *OpenJob) Wait(ctx context.Context, deadline time.Time, stop bool, wake func(string)) (JobView, error) {
	delivered, kept := false, false
	for {
		row, err := j.service.Jobs.Get(ctx, j.principal, j.row.ID)
		if err != nil {
			return JobView{}, err
		}
		if row.Run != j.row.Run || row.Started != j.row.Started {
			return JobView{}, domain.ErrOpenJob
		}
		j.row = row
		v, err := j.view(ctx)
		if err != nil {
			return JobView{}, err
		}
		if v.Status != "running" && v.Status != "paused" {
			return v, nil
		}
		if stop && !row.Stop {
			if err = j.service.Jobs.RequestStop(ctx, row); err != nil {
				return JobView{}, err
			}
			row.Stop = true
		}
		if row.Stop && !delivered {
			id, err := j.service.Workflows.Runs.SignalRunStop(ctx, j.principal, row.Run)
			if err == nil {
				if id != "" {
					wake(id)
				}
				delivered = true
				continue
			}
			if !errors.Is(err, run.ErrNotStoppable) && !errors.Is(err, run.ErrNoRun) {
				return JobView{}, err
			}
		}
		if v.Status == "paused" && !kept {
			life := 7 * 24 * time.Hour
			if svc := j.service.Workflows.Forms; svc != nil && svc.Global >= time.Second {
				life = svc.Global
			}
			if err = j.service.Jobs.Keep(ctx, row, life); err != nil {
				return JobView{}, err
			}
			kept = true
		}
		left := time.Until(deadline)
		if left <= 0 || v.Form != nil {
			return v, nil
		}
		timer := time.NewTimer(min(left, time.Second))
		select {
		case <-ctx.Done():
			timer.Stop()
			return JobView{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func (j *OpenJob) view(ctx context.Context) (JobView, error) {
	row := j.row
	s := j.service
	v := JobView{ID: row.ID, Op: row.Op, Run: row.Run, Status: "running", Message: row.Message, Conversation: row.Conversation}
	if row.Ending != nil && row.Ending.Failure != nil {
		return endingView(v, row.Ending), nil
	}
	r, err := s.Workflows.Runs.Get(ctx, j.principal, row.Run)
	limit := s.Workflows.MaxTime
	if limit <= 0 {
		limit = time.Hour
	}
	before := time.Now().UTC().Add(-limit - 15*time.Minute)
	if errors.Is(err, run.ErrNoRun) {
		if row.Ending != nil {
			v = endingView(v, row.Ending)
			if row.Mode == "advanced-chat" && row.Message != nil {
				answer, err := s.Store.OpenJobReply(ctx, j.principal, "", *row.Message)
				if err != nil {
					return JobView{}, err
				}
				if answer.Saved {
					v.Answer = &answer.Answer
					v.Conversation = &answer.Conversation
				}
			}
			return v, nil
		}
		if started, _ := row.StartTime(); started.Before(before) {
			return j.fail(ctx, v, "run_not_confirmed")
		}
		return v, nil
	}
	if err != nil {
		return JobView{}, err
	}
	if (r.Status == "running" || r.Status == "scheduled") && r.Created.Before(before) {
		stalled, err := s.Store.OpenJobStalled(ctx, j.principal, row.Run, before)
		if err != nil {
			return JobView{}, err
		}
		if stalled {
			return j.fail(ctx, v, "run_stalled")
		}
	}
	if r.Status == "paused" || r.Terminal() && len(r.Outputs) > 0 {
		state, err := s.Workflows.StreamState(ctx, j.principal, row.Run, r.Status == "paused", false)
		if err != nil {
			return JobView{}, err
		}
		r = state.Run
		if len(state.Forms) > 0 {
			v.Form = &state.Forms[0].Record
			v.Draft = r.Version == "draft"
		}
	}
	v.Status, v.Outputs = r.Status, r.Outputs
	if v.Status == "scheduled" {
		v.Status = "running"
	}
	if v.Status == "partial-succeeded" {
		v.Status = "succeeded"
	}
	if r.Error != "" {
		v.Error = &r.Error
	}
	if !r.Terminal() {
		return v, nil
	}
	if row.Mode == "advanced-chat" {
		answer, err := s.Store.OpenJobReply(ctx, j.principal, row.Run, "")
		if err != nil {
			return JobView{}, err
		}
		if answer.ID != "" {
			if !answer.Saved && (r.Finished == nil || time.Since(*r.Finished) < time.Minute) {
				v.Status, v.Outputs, v.Error = "running", nil, nil
				return v, nil
			}
			v.Message, v.Conversation = &answer.ID, &answer.Conversation
			if answer.Saved {
				v.Answer = &answer.Answer
			}
		}
	}
	if row.Ending == nil {
		_, err = s.Jobs.Settle(ctx, row, domain.JobEnding{Status: v.Status, Error: v.Error})
		if err != nil {
			return JobView{}, err
		}
	}
	return v, nil
}

func (j *OpenJob) fail(ctx context.Context, v JobView, reason string) (JobView, error) {
	ending := domain.JobEnding{Status: "failed", Failure: &reason}
	won, err := j.service.Jobs.Settle(ctx, j.row, ending)
	if err != nil {
		return JobView{}, err
	}
	if !won {
		current, err := j.service.Jobs.Get(ctx, j.principal, j.row.ID)
		if err != nil {
			return JobView{}, err
		}
		if current.Run != j.row.Run || current.Ending == nil {
			return JobView{}, domain.ErrOpenJob
		}
		ending = *current.Ending
	}
	return endingView(v, &ending), nil
}

func endingView(v JobView, e *domain.JobEnding) JobView {
	v.Status, v.Error = e.Status, e.Error
	if e.Failure != nil {
		message := "run start was not confirmed; it may still execute"
		if *e.Failure == "run_stalled" {
			message = "run passed the workflow time limit without finishing; its worker may have stopped"
		}
		v.Error = &message
	}
	return v
}
