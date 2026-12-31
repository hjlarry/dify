package repo

import (
	"context"
	"encoding/json"
	"maps"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// FailJob applies a terminal outcome only to the leased version of the
// work. A later import, a pause or deletion makes an old failure obsolete.
func (s *Store) FailJob(ctx context.Context, j domain.Job, reason string) error {
	switch j.Kind {
	case "vector_usage":
		return s.Finish(ctx, j, nil)
	case "ingest":
		_, err := s.AdvanceIngest(ctx, j, domain.Scope{}, domain.IndexSource{}, domain.IngestStep{Next: "error", Reason: reason})
		return err
	case "csv", "summary", "refresh":
	default:
		return domain.ErrLease
	}
	return s.documentJob(ctx, j, func(q *sqlc.Queries, d domain.IndexSource) error {
		report, err := j.Report()
		if err != nil {
			return err
		}
		if j.Kind == "csv" && report == nil {
			report = &domain.ImportReport{Failed: 1}
		}
		if report != nil {
			report.Fail(reason)
			return finish(ctx, q, j, report)
		}
		if j.Kind == "summary" || j.Details["summary_node"] != nil {
			if err = endSummary(ctx, q, j, "error", reason); err != nil {
				return err
			}
			return finish(ctx, q, j, nil)
		}
		newer, err := superseded(ctx, q, j)
		if err != nil {
			return err
		}
		staged := j.Details["initial"] == true || j.Details["rebuild"] == true
		if newer || d.Document == "" || d.Paused || d.Archived || !d.Enabled ||
			staged && (d.Status != "indexing" || d.Batch != j.Details["batch"]) || !staged && d.Status != "completed" {
			return finish(ctx, q, j, nil)
		}
		// Retain only the durable publication inputs, including the previous
		// route and cleanup IDs. A manual retry must authorize its own actor.
		details := maps.Clone(j.Details)
		if details == nil {
			details = object{}
		}
		for _, k := range []string{"actor", "credential_id", "resource"} {
			delete(details, k)
		}
		if !staged {
			details["rebuild"] = true
			details["batch"] = d.Batch
		}
		data, err := json.Marshal(details)
		if err != nil {
			return err
		}
		if err = saveFailure(ctx, q, j, d, reason); err != nil {
			return err
		}
		return leased(q.ParkFailedIndex(ctx, sqlc.ParkFailedIndexParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, JobID: j.ID, Lease: j.Lease, Reason: reason, Details: data}))
	})
}
