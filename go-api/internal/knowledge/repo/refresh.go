package repo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/db"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) IndexWork(ctx context.Context, j domain.Job) (domain.IndexWork, error) {
	var work domain.IndexWork
	err := s.documentJob(ctx, j, func(q *sqlc.Queries, d domain.IndexSource) error {
		var e error
		work, e = s.indexWork(ctx, q, j, d)
		return e
	})
	return work, err
}

func (s *Store) indexWork(ctx context.Context, q *sqlc.Queries, j domain.Job, d domain.IndexSource) (domain.IndexWork, error) {
	w := domain.IndexWork{Source: d}
	k, err := s.index(ctx, q, j.Tenant, j.Dataset)
	if errors.Is(err, domain.ErrMissing) && d.Document == "" {
		return w, nil
	}
	if err != nil {
		return w, err
	}
	w.Index = k
	if d.Document == "" || j.Kind == "purge" && j.Details["auto_disable"] == true {
		return w, nil
	}
	if j.Kind == "purge" {
		return w, domain.ErrIndexChanged
	}
	if j.Details["rebuild"] == true {
		w.Current = d.Status == "indexing" && d.Pending() && j.Details["batch"] == d.Batch
	} else if j.Details["initial"] == true {
		w.Initial = d.Status == "indexing" && d.Pending() && j.Details["batch"] == d.Batch
		w.Current = w.Initial
	} else {
		w.Current = d.Status == "completed" && d.Completed
	}
	if !w.Current {
		return w, nil
	}
	ids := j.IDs("segments")
	rows, err := q.ReadIndexSegments(ctx, sqlc.ReadIndexSegmentsParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Ids: ids})
	if err != nil {
		return w, err
	}
	byID := make(map[string]int, len(rows))
	for _, r := range rows {
		seg := domain.IndexSegment{IndexNode: domain.IndexNode{ID: r.ID, Node: r.Node, Hash: r.Hash, Content: r.Content, Status: r.Status, Enabled: r.Enabled}, Files: r.Files}
		if len(r.Keywords) > 0 {
			if err = json.Unmarshal(r.Keywords, &seg.Keywords); err != nil {
				return w, err
			}
		}
		byID[r.ID] = len(w.Segments)
		w.Segments = append(w.Segments, seg)
	}
	nodes, err := q.ReadRelatedIndexNodes(ctx, sqlc.ReadRelatedIndexNodesParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Ids: ids})
	if err != nil {
		return w, err
	}
	for _, r := range nodes {
		i, ok := byID[r.Segment]
		if !ok {
			continue
		}
		seg := &w.Segments[i]
		v := domain.IndexNode{ID: r.ID, Node: r.Node, Hash: r.Hash, Content: r.Content, Enabled: r.Enabled, Status: r.Status}
		if r.Kind == "summary" {
			seg.Summaries = append(seg.Summaries, v)
		} else {
			seg.Children = append(seg.Children, v)
		}
	}
	return w, nil
}

func (s *Store) verifyWork(ctx context.Context, q *sqlc.Queries, j domain.Job, a domain.Scope, d domain.IndexSource, w domain.IndexWork) error {
	current, err := s.indexWork(ctx, q, j, d)
	if err != nil {
		return err
	}
	if !current.Index.SameStore(w.Index) || !reflect.DeepEqual(current.Source, w.Source) || !reflect.DeepEqual(current.Segments, w.Segments) || current.Current != w.Current || current.Initial != w.Initial {
		return domain.ErrIndexChanged
	}
	if w.Current {
		return sameActor(ctx, q, j, a)
	}
	return nil
}

// Serialize each read/modify/write of a shared keyword table under the dataset
// row lock, including legacy file-backed tables. Replacement is idempotent if
// the transaction has to be retried after uploading the object.
func (s *Store) writeKeywords(ctx context.Context, q *sqlc.Queries, j domain.Job, change domain.IndexUpdate) error {
	if len(change.Drop) == 0 && len(change.Terms) == 0 {
		return nil
	}
	r, err := q.LegacyKeywordIndex(ctx, sqlc.LegacyKeywordIndexParams{Tenant: j.Tenant, Dataset: j.Dataset})
	if errors.Is(err, pgx.ErrNoRows) {
		if len(change.Terms) == 0 {
			return nil
		}
		r.DataSourceType = cmp.Or(s.KeywordStorage, "database")
	} else if err != nil {
		return err
	}
	key := keyword.ObjectKey(j.Tenant, j.Dataset)
	raw := []byte(r.KeywordTable)
	if r.DataSourceType != "database" {
		raw, err = s.Objects.Read(ctx, key, 1<<30)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	table, err := keyword.Decode(raw)
	if err != nil {
		return err
	}
	table.Replace(change.Drop, change.Terms)
	raw, err = table.Encode(j.Dataset)
	if err != nil {
		return err
	}
	if r.DataSourceType != "database" {
		if err = s.Objects.Replace(ctx, key, raw); err != nil {
			return err
		}
		raw = nil
	}
	if err = q.StoreKeywordTable(ctx, sqlc.StoreKeywordTableParams{Tenant: j.Tenant, Dataset: j.Dataset, Data: string(raw), Storage: r.DataSourceType}); err != nil {
		return err
	}
	if len(change.Terms) == 0 {
		return nil
	}
	entries, err := json.Marshal(change.Terms)
	if err != nil {
		return err
	}
	return q.StoreSegmentKeywords(ctx, sqlc.StoreSegmentKeywordsParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Nodes: slices.Collect(maps.Keys(change.Terms)), Entries: entries})
}

func (s *Store) CommitIndex(ctx context.Context, j domain.Job, a domain.Scope, w domain.IndexWork, change domain.IndexUpdate) error {
	if j.Kind != "refresh" && j.Kind != "purge" {
		return domain.ErrLease
	}
	return s.documentJob(ctx, j, func(q *sqlc.Queries, d domain.IndexSource) error {
		if err := s.verifyWork(ctx, q, j, a, d, w); err != nil {
			return err
		}
		if w.Index.Dataset != "" {
			if err := s.writeKeywords(ctx, q, j, change); err != nil {
				return err
			}
		}
		// Persist the refresh with the completed purge. A billing outage must
		// never replay vector deletion or hold up file cleanup.
		if change.RefreshUsage {
			if err := q.QueueVectorUsageRefresh(ctx, sqlc.QueueVectorUsageRefreshParams{Tenant: j.Tenant, Dataset: j.Dataset}); err != nil {
				return err
			}
		}
		files := j.IDs("files")
		if j.Details["settings"] == true || j.Details["auto_disable"] == true {
			files = nil
		}
		if w.Current && j.Details["rebuild"] == true {
			n, err := q.FinishDatasetRebuild(ctx, sqlc.FinishDatasetRebuildParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Batch: d.Batch})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrIndexChanged
			}
		}
		if w.Initial {
			if len(w.Segments) == 0 {
				return domain.ErrNoChunks
			}
			if version := domain.Text(d.Source.Info[domain.NotionPending]); version != "" {
				d.Source.Info["last_edited_time"] = version
			}
			delete(d.Source.Info, domain.NotionPending)
			delete(d.Source.Info, domain.NotionRecoverable)
			pending, _ := d.Source.Info[domain.PendingFiles].([]any)
			for _, id := range pending {
				if f := domain.Text(id); f != "" {
					files = append(files, f)
				}
			}
			delete(d.Source.Info, domain.PendingFiles)
			raw, err := json.Marshal(d.Source.Info)
			if err != nil {
				return err
			}
			summary, err := q.CompleteIndexSegments(ctx, sqlc.CompleteIndexSegmentsParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Info: string(raw), Elapsed: change.Elapsed})
			if err != nil {
				return err
			}
			if summary && d.Form != "qa_model" && w.Index.Technique == "high_quality" {
				if err = queue(ctx, q, a, j.Document, "summary", nil); err != nil {
					return err
				}
			}
		}
		if len(files) > 0 {
			slices.Sort(files)
			if err := queue(ctx, q, j.Scope(), j.Document, "files", object{"files": slices.Compact(files)}); err != nil {
				return err
			}
		}
		if j.Details["summary_node"] != nil {
			if len(w.Segments) == 1 && w.Publish(w.Segments[0]) && d.NeedSummary && d.Summary["enable"] == true && w.Index.Technique == "high_quality" {
				if err := endSummary(ctx, q, j, "completed", ""); err != nil {
					return err
				}
			} else if err := endSummary(ctx, q, j, "error", "Summary indexing was superseded."); err != nil {
				return err
			}
		}
		report, err := j.Report()
		if err != nil {
			return err
		}
		if report != nil && !w.Current {
			report.Fail("The document is no longer available.")
		}
		return finish(ctx, q, j, report)
	})
}

// Multiple documents may bind the same physical attachment point. Serialize
// these writes but keep model requests and network storage outside SQL locks.
func (s *Store) PublishVectors(ctx context.Context, j domain.Job, a domain.Scope, w domain.IndexWork, files []string, write func(context.Context, []string) error) error {
	if w.Index.Multimodal || j.Details["multimodal"] == true {
		lease, err := db.TryLease(ctx, s.Cache, s.cacheKey("knowledge:attachment_points:"+j.Tenant+":"+j.Dataset), 30*time.Second)
		if err != nil {
			return err
		}
		if lease == nil {
			return domain.ErrIndexChanged
		}
		defer lease.Release()
		ctx = lease.Context
	}
	var shared []string
	err := s.documentJob(ctx, j, func(q *sqlc.Queries, d domain.IndexSource) error {
		if err := s.verifyWork(ctx, q, j, a, d, w); err != nil {
			return err
		}
		if len(files) > 0 && w.Index.Multimodal {
			var err error
			shared, err = q.ActiveAttachmentNodes(ctx, sqlc.ActiveAttachmentNodesParams{Tenant: j.Tenant, Dataset: j.Dataset, Files: files})
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return write(ctx, shared)
}
