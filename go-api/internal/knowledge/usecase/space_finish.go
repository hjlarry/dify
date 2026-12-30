package usecase

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

var errSourceRunning = errors.New("KnowledgeFS source import is in progress")

func (s *Service) RunSourceFinishes(ctx context.Context, batch int) error {
	if batch < 1 || batch > 1000 || s.Spaces == nil || s.ProductJSON == nil {
		return domain.ErrProductOperation
	}
	for range batch {
		job, err := s.Store.ClaimSourceFinish(ctx)
		if err != nil || job == nil {
			return err
		}
		work, cancel := context.WithTimeout(ctx, 50*time.Second)
		session := sourceSession{s, ConsoleProduct(job.Tenant, job.Account, job.Control)}
		err = session.finishImport(work, job.Source, job.Workflow)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		retry := errors.Is(err, errSourceRunning) || errors.Is(err, domain.ErrRetrieval) || errors.Is(err, domain.SpaceRejection(409)) || errors.Is(err, context.DeadlineExceeded)
		if settle := s.Store.SettleSourceFinish(ctx, *job, retry); settle != nil {
			return settle
		}
		if err != nil && (!retry || job.Attempts >= 300) {
			return err
		}
	}
	return nil
}

func (i sourceSession) enqueueFinish(ctx context.Context, source, workflow string) error {
	return i.service.Store.EnqueueSourceFinish(ctx, domain.SourceFinish{Tenant: i.target.Tenant, Account: i.target.User, Control: i.target.Control, Source: source, Workflow: workflow})
}

func (i sourceSession) finishImport(ctx context.Context, source, workflow string) error {
	run, err := i.loadWorkflow(ctx, workflow)
	if err != nil {
		return err
	}
	if id := run["source_id"]; id != nil && id != source {
		return domain.ErrProductOperation
	}
	switch run["state"] {
	case "queued", "running", "crawling", "importing", "syncing":
		return errSourceRunning
	}
	row, err := i.readSource(ctx, source)
	if err != nil {
		return err
	}
	metadata, _ := row["metadata"].(domain.Object)
	pending := domain.ImportFor(metadata, "pendingImport", workflow)
	last := domain.ImportFor(metadata, "lastImport", workflow)
	if pending == nil && last == nil {
		return nil
	}
	// A delayed worker cannot replace a newer import on this source.
	if pending == nil && metadata["pendingImport"] != nil {
		return nil
	}
	version := row["version"]
	end := func(marker domain.Object, state string) (domain.Object, error) {
		return i.update(ctx, source, version, state, domain.Object{"pendingImport": nil, "lastImport": marker, "preview": false})
	}
	if run["state"] != "completed" {
		if pending != nil {
			_, err = end(pending.Failed(run), "error")
		}
		return err
	}

	ended, _ := metadata["lastImport"].(domain.Object)
	revision, recorded := domain.SpaceRevisionValue(ended["policyRevision"])
	marker := last
	if last == nil || ended["state"] != "completed" {
		if pending != nil {
			marker = pending
		}
		revision, err = i.policyRevision(ctx, source)
		if err != nil {
			return err
		}
		written, err := end(marker.Complete(revision), "active")
		if err != nil {
			return err
		}
		version, recorded = written["version"], true
	}

	policy, err := marker.SyncPolicy()
	if err != nil {
		return err
	}
	if !recorded {
		revision, err = i.policyRevision(ctx, source)
		if err != nil {
			return err
		}
	}
	err = i.replacePolicy(ctx, source, revision, version, policy)
	switch {
	case errors.Is(err, domain.SpaceRejection(409)) && recorded:
		current, readErr := i.policyRevision(ctx, source)
		if readErr != nil {
			return readErr
		}
		// The original write succeeded, or a later user edit superseded it.
		if current != revision {
			return nil
		}
	case errors.Is(err, domain.SpaceRejection(400)) && marker.Kind == "website-crawl-import":
		return errSourceRunning
	}
	return err
}

func (i sourceSession) markPending(ctx context.Context, source string, m domain.ImportMarker) error {
	row, err := i.readSource(ctx, source)
	if err != nil {
		return err
	}
	metadata, _ := row["metadata"].(domain.Object)
	if row["status"] == "syncing" && reflect.DeepEqual(domain.ImportFor(metadata, "pendingImport", m.Workflow), &m) {
		return nil
	}
	_, err = i.update(ctx, source, row["version"], "syncing", domain.Object{"preview": false, "pendingImport": m.Pending()})
	return err
}

func (i sourceSession) resumeImport(ctx context.Context, run domain.Object) error {
	source, workflow := productText(run, "source_id"), productText(run, "id")
	if source == "" {
		return nil
	}
	row, err := i.readSource(ctx, source)
	if err != nil {
		return err
	}
	metadata, _ := row["metadata"].(domain.Object)
	last := domain.ImportFor(metadata, "lastImport", workflow)
	pending := domain.ImportFor(metadata, "pendingImport", workflow)
	m := last
	if m == nil {
		m = pending
	}
	if m == nil {
		m = domain.ImportFor(metadata, "initialImport", workflow)
	}
	if m == nil {
		return nil
	}
	if last != nil || pending == nil || row["status"] != "syncing" {
		_, err = i.update(ctx, source, row["version"], "syncing", domain.Object{"preview": false, "initialImport": nil, "lastImport": nil, "pendingImport": m.Pending()})
		if errors.Is(err, domain.SpaceRejection(409)) {
			err = nil
		}
	}
	if queued := i.enqueueFinish(ctx, source, workflow); queued != nil {
		return queued
	}
	return err
}
