package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Jobs interface {
	ReserveIdleTiDB(context.Context, int) ([]domain.IdleTiDB, error)
	RecordIdleTiDB(context.Context, []domain.IdleTiDB, []domain.IdleTiDB) error
	PendingIdleTiDB(context.Context, string) ([]domain.IdleTiDB, error)
	MarkIdleTiDB(context.Context, []domain.IdleTiDB) error
	PendingInactivityNotices(context.Context, string) ([]string, error)
	InactivityNotice(context.Context, string) (domain.InactivityNotice, error)
	MarkInactiveNotices(context.Context, string, []string) error
	FailJob(context.Context, domain.Job, string) error
	BeginSummary(context.Context, domain.Job, domain.Scope) (domain.IndexWork, error)
	StageSummary(context.Context, domain.Job, domain.Scope, domain.IndexWork, string, int) error
	PublishVectors(context.Context, domain.Job, domain.Scope, domain.IndexWork, []string, func(context.Context, []string) error) error
	PruneLegacyEmbeddings(context.Context, time.Time) error
	PendingDatasetJobs(context.Context) (int64, error)
	InactiveDatasets(context.Context, time.Time, string) ([]domain.InactiveDataset, error)
	DisableInactiveDataset(context.Context, domain.InactiveDataset, time.Time, bool) error
	QueueDeferredUpgradeCleanup(context.Context) error
	DetachUploads(context.Context, domain.Job) ([]string, error)
	IndexWork(context.Context, domain.Job) (domain.IndexWork, error)
	CommitIndex(context.Context, domain.Job, domain.Scope, domain.IndexWork, domain.IndexUpdate) error
	PinIndex(context.Context, domain.Job, domain.Index) error
	ReserveVectorSpace(context.Context, string, string, domain.VectorBudget) error
	AdvanceIngest(context.Context, domain.Job, domain.Scope, domain.IndexSource, domain.IngestStep) (domain.IndexSource, error)
	IndexActor(context.Context, domain.Job, bool) (domain.Scope, error)
	Claim(context.Context, []string, time.Duration) (domain.Job, bool, error)
	Renew(context.Context, domain.Job, time.Duration) error
	Retry(context.Context, domain.Job, time.Duration, string) error
	Finish(context.Context, domain.Job, *domain.ImportReport) error
	JobActor(context.Context, string, string) (string, error)
	ExpireReports(context.Context) error
	EnqueueCSV(context.Context, domain.SegmentRef, string) (string, error)
	ImportReport(context.Context, string, string) (string, *domain.ImportReport, error)
}

func (s *Service) CSVStatus(ctx context.Context, a domain.Scope, id string) (domain.Object, error) {
	if uuid.Validate(id) != nil {
		return nil, domain.ErrImport
	}
	dataset, report, err := s.Store.ImportReport(ctx, a.Tenant, id)
	if err != nil {
		return nil, err
	}
	if _, err = s.Console(ctx, dataset, "dataset_readonly", false); err != nil {
		if errors.Is(err, domain.ErrMissing) {
			return nil, domain.ErrImport
		}
		return nil, err
	}
	out := domain.Object{"job_id": id, "job_status": "waiting"}
	if report != nil {
		out["result"], out["job_status"] = report, "completed"
		if report.Success == 0 {
			out["job_status"] = "error"
		}
	}
	return out, nil
}

func (s *Service) importActor(ctx context.Context, j domain.Job) (domain.Scope, error) {
	a, err := s.Store.IndexActor(ctx, j, s.Auth.Config.RBACEnabled)
	if err != nil || a.Service() {
		return a, err
	}
	if a.RBAC {
		ok, err := s.Auth.Enterprise.CheckAccess(ctx, a.Tenant, a.Account, "dataset_edit", "dataset", a.Dataset)
		if err != nil {
			return a, err
		}
		if !ok {
			return a, domain.ErrForbidden
		}
	} else if !legacyRole(a.Role, "dataset_edit", false) {
		return a, domain.ErrForbidden
	}
	return a, nil
}

// ImportCSV changes the leased job to refresh in the same transaction
// that inserts segments. Only the indexing stage publishes successful rows.
func (s *Service) ImportCSV(ctx context.Context, j domain.Job) error {
	if j.Kind != "csv" {
		return domain.ErrLease
	}
	batch := domain.CSVBatch{Job: j}
	fail := func(reason string) error {
		batch.Report.Fail(reason)
		return s.Store.Finish(ctx, j, &batch.Report)
	}
	const unavailable = "The dataset, document or uploaded file is unavailable."
	actor, err := s.importActor(ctx, j)
	if err != nil {
		return fail(unavailable)
	}
	ref := domain.SegmentRef{Scope: actor, Document: j.Document}
	parent, err := s.Store.SegmentParent(ctx, ref)
	if err != nil {
		return fail(unavailable)
	}
	upload, err := s.Files.Store.Upload(ctx, j.Tenant, domain.Text(j.Details["file"]))
	if err != nil || upload.Extension != "csv" {
		return fail(unavailable)
	}
	data, err := s.Files.Bytes(ctx, upload)
	if err != nil {
		return fail(unavailable)
	}
	var rows []domain.SegmentInput
	rows, batch.Report = domain.ParseSegmentCSV(data, parent.Form)
	if len(rows) == 0 {
		return s.Store.Finish(ctx, j, &batch.Report)
	}
	if err = parent.Writable(false); err != nil {
		return fail(err.Error())
	}
	change := domain.SegmentChange{Kind: "create", Parent: parent, Inputs: rows, CSV: &batch}
	if err = s.prepareSegments(ctx, ref, &change); err == nil {
		_, err = s.Store.MutateSegments(ctx, ref, change)
	}
	if err != nil && !errors.Is(err, domain.ErrLease) && ctx.Err() == nil {
		return fail("Could not save the valid rows.")
	}
	return err
}

func (s *Service) CleanFiles(ctx context.Context, j domain.Job) error {
	paths, err := s.Store.DetachUploads(ctx, j)
	if err != nil {
		return err
	}
	for _, key := range paths {
		if err = s.Files.Objects.Remove(ctx, key); err != nil {
			return err
		}
	}
	return s.Store.Finish(ctx, j, nil)
}
