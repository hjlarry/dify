package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Fan out once under the parent lease. A retry or a single failing model
// call cannot replay already generated summaries for other segments.
func (s *Store) BeginSummary(ctx context.Context, j domain.Job, a domain.Scope) (domain.IndexWork, error) {
	var result domain.IndexWork
	if j.Kind != "summary" {
		return result, domain.ErrLease
	}
	err := s.documentJob(ctx, j, func(q *sqlc.Queries, d domain.IndexSource) error {
		skip := func() error {
			if e := endSummary(ctx, q, j, "error", "Summary generation was superseded."); e != nil {
				return e
			}
			return finish(ctx, q, j, nil)
		}
		if d.Document == "" || !d.NeedSummary || d.Form == "qa_model" || d.Technique != "high_quality" || d.Summary["enable"] != true || d.Status != "completed" || !d.Completed || d.Paused || !d.Enabled || d.Archived {
			return skip()
		}
		if err := sameActor(ctx, q, j, a); err != nil {
			return err
		}
		id := domain.Text(j.Details["summary_id"])
		if id == "" {
			if err := q.QueueSegmentSummaries(ctx, sqlc.QueueSegmentSummariesParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, JobID: j.ID, Lease: j.Lease, Ids: j.IDs("segments")}); err != nil {
				return err
			}
			return finish(ctx, q, j, nil)
		}
		w, err := s.indexWork(ctx, q, j, d)
		if err != nil {
			return err
		}
		if len(w.Segments) != 1 {
			return skip()
		}
		seg := w.Segments[0]
		if !w.Publish(seg) || seg.Hash != domain.Text(j.Details["hash"]) || seg.Node != domain.Text(j.Details["parent_node"]) {
			return skip()
		}
		found := false
		for _, h := range seg.Summaries {
			if h.ID == id {
				found = true
			}
		}
		if !found && (len(seg.Summaries) > 0 || j.Details["previous"] == true) {
			return skip()
		}
		n, err := q.BeginSegmentSummary(ctx, sqlc.BeginSegmentSummaryParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Segment: seg.ID, ID: id})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrIndexChanged
		}
		result, err = s.indexWork(ctx, q, j, d)
		return err
	})
	return result, err
}

func (s *Store) StageSummary(ctx context.Context, j domain.Job, a domain.Scope, w domain.IndexWork, content string, tokens int) error {
	id := domain.Text(j.Details["summary_id"])
	if j.Kind != "summary" || id == "" || len(w.Segments) != 1 || content == "" || tokens < 0 || tokens > 2147483647 {
		return domain.ErrIndexChanged
	}
	return s.documentJob(ctx, j, func(q *sqlc.Queries, d domain.IndexSource) error {
		if err := s.verifyWork(ctx, q, j, a, d, w); err != nil {
			return err
		}
		seg := w.Segments[0]
		var old []string
		for _, h := range seg.Summaries {
			if h.ID == id && h.Node != "" {
				old = append(old, h.Node)
			}
		}
		node := uuid.NewString()
		n, err := q.StageSegmentSummary(ctx, sqlc.StageSegmentSummaryParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Segment: seg.ID, ID: id, Content: content, Node: node, Hash: domain.TextHash(content), Tokens: int32(tokens)})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrIndexChanged
		}
		return promote(ctx, q, j, "refresh", object{"segments": []string{seg.ID}, "summary_id": id, "summary_node": node, "nodes": old,
			"collection": w.Index.Collection, "backend": w.Index.Backend})
	})
}

func endSummary(ctx context.Context, q *sqlc.Queries, j domain.Job, status, reason string) error {
	id, segments := domain.Text(j.Details["summary_id"]), j.IDs("segments")
	if id == "" || len(segments) != 1 {
		return nil
	}
	_, err := q.EndSegmentSummary(ctx, sqlc.EndSegmentSummaryParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Segment: segments[0], ID: id, Node: domain.Text(j.Details["summary_node"]), Status: status, Reason: reason})
	return err
}
