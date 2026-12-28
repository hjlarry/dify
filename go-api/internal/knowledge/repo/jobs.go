package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Claim(ctx context.Context, kinds []string, ttl time.Duration) (domain.Job, bool, error) {
	var job domain.Job
	q := sqlc.New(s.Pool)
	lease := uuid.NewString()
	r, err := q.ClaimKnowledgeJob(ctx, sqlc.ClaimKnowledgeJobParams{Kinds: kinds, Lease: lease, TtlMs: max(1, ttl.Milliseconds())})
	if errors.Is(err, pgx.ErrNoRows) {
		return job, false, nil
	}
	if err != nil {
		return job, false, err
	}
	job = domain.Job{ID: r.ID, Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Kind: r.Kind, Details: jsonObject(r.Details), Lease: lease, Attempt: int(r.Attempt)}
	return job, true, nil
}

func leased(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrLease
	}
	return nil
}
func (s *Store) Renew(ctx context.Context, j domain.Job, ttl time.Duration) error {
	return leased(sqlc.New(s.Pool).ExtendKnowledgeLease(ctx, sqlc.ExtendKnowledgeLeaseParams{Tenant: j.Tenant, Dataset: j.Dataset, JobID: j.ID, Lease: j.Lease, TtlMs: max(1, ttl.Milliseconds())}))
}
func (s *Store) Retry(ctx context.Context, j domain.Job, delay time.Duration, reason string) error {
	return leased(sqlc.New(s.Pool).RetryKnowledgeLease(ctx, sqlc.RetryKnowledgeLeaseParams{Tenant: j.Tenant, Dataset: j.Dataset, JobID: j.ID, Lease: j.Lease, DelayMs: max(0, delay.Milliseconds()), Reason: reason}))
}
func lockJob(ctx context.Context, q *sqlc.Queries, j domain.Job) error {
	_, err := q.LockKnowledgeLease(ctx, sqlc.LockKnowledgeLeaseParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, JobID: j.ID, Lease: j.Lease, Kind: j.Kind})
	return missing(err, domain.ErrLease)
}
func promote(ctx context.Context, q *sqlc.Queries, j domain.Job, kind string, details object) error {
	if details == nil {
		details = object{}
	}
	for _, field := range []string{"actor", "credential_id", "resource"} {
		if v, ok := j.Details[field]; ok {
			details[field] = v
		}
	}
	data, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return leased(q.PromoteKnowledgeJob(ctx, sqlc.PromoteKnowledgeJobParams{Tenant: j.Tenant, Dataset: j.Dataset, JobID: j.ID, Lease: j.Lease, NextKind: kind, Details: data}))
}

func finish(ctx context.Context, q *sqlc.Queries, j domain.Job, report *domain.ImportReport) error {
	if report != nil {
		data, err := json.Marshal(report)
		if err != nil {
			return err
		}
		return leased(q.SaveImportReport(ctx, sqlc.SaveImportReportParams{Tenant: j.Tenant, Dataset: j.Dataset, JobID: j.ID, Lease: j.Lease, Result: data}))
	}
	return leased(q.AckKnowledgeJob(ctx, sqlc.AckKnowledgeJobParams{Tenant: j.Tenant, Dataset: j.Dataset, JobID: j.ID, Lease: j.Lease}))
}
func (s *Store) Finish(ctx context.Context, j domain.Job, report *domain.ImportReport) error {
	return finish(ctx, sqlc.New(s.Pool), j, report)
}
func (s *Store) ExpireReports(ctx context.Context) error {
	return sqlc.New(s.Pool).ExpireImportReports(ctx)
}

func (s *Store) EnqueueCSV(ctx context.Context, r domain.SegmentRef, file string) (string, error) {
	jobID := uuid.NewString()
	err := s.change(ctx, r.Scope, false, func(q *sqlc.Queries) error {
		if _, err := segmentParent(ctx, q, r); err != nil {
			return err
		}
		upload, err := q.OwnDocumentUpload(ctx, sqlc.OwnDocumentUploadParams{Actor: r.Account, Tenant: r.Tenant, FileID: file})
		if err != nil {
			return missing(err, domain.ErrFile)
		}
		if upload.Extension != "csv" {
			return domain.Invalid("Invalid file type. Only CSV files are allowed")
		}
		return queue(ctx, q, r.Scope, r.Document, "csv", object{"job_id": jobID, "actor": r.Account, "file": file})
	})
	return jobID, err
}
func (s *Store) ImportReport(ctx context.Context, tenant, id string) (string, *domain.ImportReport, error) {
	r, err := sqlc.New(s.Pool).SegmentImportReport(ctx, sqlc.SegmentImportReportParams{Tenant: tenant, PublicID: id})
	if err != nil {
		return "", nil, missing(err, domain.ErrImport)
	}
	var report *domain.ImportReport
	if len(r.Result) > 0 {
		if err = json.Unmarshal(r.Result, &report); err != nil {
			return "", nil, err
		}
	}
	return r.Dataset, report, nil
}
func (s *Store) JobActor(ctx context.Context, tenant, id string) (string, error) {
	if uuid.Validate(id) != nil {
		return "", domain.ErrForbidden
	}
	role, err := sqlc.New(s.Pool).KnowledgeJobActor(ctx, sqlc.KnowledgeJobActorParams{Tenant: tenant, Actor: id})
	return role, missing(err, domain.ErrForbidden)
}

// IndexActor restores authority from live rows. Job details only identify
// the key or workspace member and never carry a bearer token or cached grants.
func (s *Store) IndexActor(ctx context.Context, j domain.Job, rbac bool) (domain.Scope, error) {
	q := sqlc.New(s.Pool)
	a := j.Scope()
	if err := lockJob(ctx, q, j); err != nil {
		return a, err
	}
	return jobActor(ctx, q, j, rbac)
}
func jobActor(ctx context.Context, q *sqlc.Queries, j domain.Job, rbac bool) (domain.Scope, error) {
	a := j.Scope()
	a.Account = domain.Text(j.Details["actor"])
	if key, ok := j.Details["credential_id"]; ok {
		a.Credential = domain.Text(key)
		a.Resource = j.Details["resource"] == true
		if uuid.Validate(a.Credential) != nil {
			return a, domain.ErrScope
		}
		if err := checkCredential(ctx, q, a); err != nil {
			return a, err
		}
		owner, err := q.KnowledgeOwner(ctx, a.Tenant)
		if err != nil {
			return a, missing(err, domain.ErrForbidden)
		}
		a.Account, a.Role, a.Grants = owner, "owner", []string{a.Dataset}
	} else {
		if uuid.Validate(a.Account) != nil {
			return a, domain.ErrForbidden
		}
		role, err := q.KnowledgeJobActor(ctx, sqlc.KnowledgeJobActorParams{Tenant: a.Tenant, Actor: a.Account})
		if err != nil {
			return a, missing(err, domain.ErrForbidden)
		}
		a.Role, a.RBAC = role, rbac
	}
	return a, access(ctx, q, a)
}
