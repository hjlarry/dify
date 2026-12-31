package usecase

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// QueueMiss is best effort. Retain only the principal and text needed for
// quality triage. Never enqueue image grants, filters or provider credentials.
func (s *Service) QueueMiss(ctx context.Context, q domain.SpaceQuery, r domain.SpaceResult) {
	if len(r.Items) != 0 || s.Spaces == nil || s.SendMiss == nil {
		return
	}
	event := domain.RetrievalMiss{EventID: uuid.NewString(), Query: strings.TrimSpace(q.Query), Mode: r.Mode, Trace: strings.TrimSpace(cmp.Or(r.AnswerTrace, r.Trace))}
	c := q.Caller
	job := domain.MissJob{Tenant: c.Tenant, App: c.App, User: c.User, Role: c.Role, SourceApp: c.SourceApp, Control: q.ControlSpace, Event: event}
	if !job.Valid() {
		return
	}
	publish, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	if err := s.Store.EnqueueMiss(publish, job); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "could not enqueue a workflow retrieval miss", "event_id", event.EventID)
	}
}

func (s *Service) RunMisses(ctx context.Context, batch int) error {
	if batch < 1 || batch > 1000 || s.Spaces == nil || s.SendMiss == nil {
		return domain.ErrSpaceDisabled
	}
	for range batch {
		job, err := s.Store.ClaimMiss(ctx)
		if err != nil || job == nil {
			return err
		}
		// Leave ten seconds of the queue lease to settle the result.
		work, cancel := context.WithTimeout(ctx, 50*time.Second)
		grant, err := s.Spaces.grant(work, job.Access())
		if err == nil {
			err = s.SendMiss(work, grant, job.Event)
		}
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		retry := err != nil && !errors.Is(err, domain.ErrSpaceDenied) && !errors.Is(err, domain.ErrSpaceDisabled) && !errors.Is(err, domain.ErrSpaceRequest)
		if err != nil && (!retry || job.Retries == 3) {
			slog.WarnContext(ctx, "workflow retrieval miss rejected or exhausted", "event_id", job.Event.EventID)
		}
		if err = s.Store.SettleMiss(ctx, *job, retry); err != nil {
			return err
		}
	}
	return nil
}
