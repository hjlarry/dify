package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) RunInitialSources(ctx context.Context, batch, lease int) error {
	if batch < 1 || batch > 1000 || lease < 1 || lease > 600 || s.Spaces == nil || s.ProductJSON == nil {
		return domain.ErrProductOperation
	}
	for range batch {
		// Bound external calls by this receipt's lifetime. A later claimant
		// resumes the workflow or uses the same idempotency key to start it.
		work, cancel := context.WithTimeout(ctx, time.Duration(lease)*time.Second)
		job, err := s.Store.ClaimInitialSource(ctx, lease)
		if err != nil || job == nil {
			cancel()
			return err
		}
		result := s.importInitial(work, job)
		cancel()
		if err = s.Store.SettleInitialSource(ctx, *job, result); err != nil && !errors.Is(err, domain.ErrLifecycleLease) {
			return err
		}
	}
	return nil
}

func (s *Service) importInitial(ctx context.Context, job *domain.InitialSource) domain.InitialOutcome {
	if job.SpaceState == "provisioning" {
		return domain.SourcePending
	}
	if job.SpaceState != "active" || job.Attempt > 181 {
		return domain.SourceFailed
	}
	plan, err := prepareInitial(*job)
	if err != nil {
		return domain.SourceFailed
	}
	target := ProductTarget{SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: job.Tenant, User: job.Account, Role: "account"}, Channel: "interactive"}, Control: job.Control}
	err = (initialImport{s, target, plan}).execute(ctx, job)
	if err == nil {
		return domain.SourceImported
	}
	var status domain.SpaceRejection
	switch {
	case errors.Is(err, errInitialPending), errors.Is(err, domain.SpaceRejection(429)), errors.Is(err, domain.ErrRetrieval):
		return domain.SourcePending
	case errors.As(err, &status), errors.Is(err, domain.ErrProductRequest), errors.Is(err, domain.ErrProductAccess), errors.Is(err, domain.ErrProductSpace), errors.Is(err, domain.ErrSourceCredential), errors.Is(err, domain.ErrProductOperation):
		return domain.SourceFailed
	default:
		// Transport interruptions, local database failures and timeouts can
		// recover without changing the admitted selection.
		return domain.SourcePending
	}
}

func (i initialImport) execute(ctx context.Context, job *domain.InitialSource) error {
	var source string
	var run domain.Object
	var err error
	if job.Workflow != "" {
		run, err = i.loadWorkflow(ctx, job.Workflow)
		if err != nil {
			return err
		}
		source = productText(run, "source_id")
	} else {
		source, err = i.sourceID(ctx)
		if err != nil {
			return err
		}
		run, err = i.startWorkflow(ctx, job, source)
		if err != nil {
			return err
		}
	}
	if job.Workflow == "" || source == "" || run["source_id"] != nil && run["source_id"] != source {
		return domain.ErrProductRequest
	}
	switch run["state"] {
	case "queued", "running", "crawling", "importing", "syncing":
		return errInitialPending
	case "completed":
		return i.activate(ctx, source)
	default:
		failure, _ := run["failure"].(domain.Object)
		detail := domain.Object{"errorCode": run["last_error_code"], "errorMessage": failure["message"], "state": run["state"], "workflowId": job.Workflow}
		if err = i.disable(ctx, source, detail); err != nil {
			return err
		}
		return domain.ErrProductOperation
	}
}
