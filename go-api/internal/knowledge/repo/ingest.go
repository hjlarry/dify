package repo

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Lock in the same order as console mutations. A deleted document can
// still have a valid job and outstanding cleanup identifiers.
func (s *Store) documentJob(ctx context.Context, j domain.Job, fn func(*sqlc.Queries, domain.IndexSource) error) error {
	if uuid.Validate(j.Document) != nil {
		return domain.ErrLease
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.LockKnowledgeDataset(ctx, sqlc.LockKnowledgeDatasetParams{Tenant: j.Tenant, Dataset: j.Dataset})
		var d domain.IndexSource
		if err == nil {
			docs, e := q.LockDocuments(ctx, sqlc.LockDocumentsParams{Tenant: j.Tenant, Dataset: j.Dataset, Ids: []string{j.Document}})
			if e != nil {
				return e
			}
			if len(docs) > 0 {
				d, e = readIndexSource(ctx, q, j.Scope(), j.Document, "")
				if e != nil {
					return e
				}
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err = lockJob(ctx, q, j); err != nil {
			return err
		}
		return fn(q, d)
	})
}

func sameActor(ctx context.Context, q *sqlc.Queries, j domain.Job, a domain.Scope) error {
	current, err := jobActor(ctx, q, j, a.RBAC)
	if err != nil {
		return err
	}
	if current.Account != a.Account || current.Role != a.Role || current.Credential != a.Credential || current.Tenant != a.Tenant || current.Dataset != a.Dataset {
		return domain.ErrForbidden
	}
	return nil
}

func superseded(ctx context.Context, q *sqlc.Queries, j domain.Job) (bool, error) {
	return q.SupersededIngest(ctx, sqlc.SupersededIngestParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, JobID: j.ID})
}

func saveFailure(ctx context.Context, q *sqlc.Queries, j domain.Job, d domain.IndexSource, reason string) error {
	restore := d.CanRestoreNotion()
	if j.Kind == "ingest" {
		delete(d.Source.Info, domain.NotionRecoverable)
		delete(d.Source.Info, domain.NotionPending)
	}
	data, err := json.Marshal(d.Source.Info)
	if err != nil {
		return err
	}
	if restore {
		return q.RestoreNotionIndex(ctx, sqlc.RestoreNotionIndexParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Info: string(data)})
	}
	return q.FailIngestion(ctx, sqlc.FailIngestionParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Info: string(data), Reason: reason})
}

// AdvanceIngest compares the source read before external work with the
// locked row, and returns an empty document when the attempt is consumed.
// No extractor or model call runs under these locks.
func (s *Store) AdvanceIngest(ctx context.Context, j domain.Job, a domain.Scope, expected domain.IndexSource, step domain.IngestStep) (domain.IndexSource, error) {
	var next domain.IndexSource
	if j.Kind != "ingest" {
		return next, domain.ErrLease
	}
	err := s.documentJob(ctx, j, func(q *sqlc.Queries, d domain.IndexSource) error {
		newer, err := superseded(ctx, q, j)
		if err != nil {
			return err
		}
		if !d.Pending() || newer {
			return finish(ctx, q, j, nil)
		}
		if expected.Document != "" && !reflect.DeepEqual(expected, d) {
			return domain.ErrIndexChanged
		}
		if step.Next == "error" {
			if err = saveFailure(ctx, q, j, d, step.Reason); err != nil {
				return err
			}
			return finish(ctx, q, j, nil)
		}
		if err = sameActor(ctx, q, j, a); err != nil {
			return err
		}
		switch step.Next {
		case "unchanged":
			if !d.CanRestoreNotion() || step.Version == "" || d.Source.Info["last_edited_time"] != step.Version {
				return domain.ErrIndexChanged
			}
			delete(d.Source.Info, domain.NotionRecoverable)
			raw, e := json.Marshal(d.Source.Info)
			if e != nil {
				return e
			}
			if e = q.RestoreNotionIndex(ctx, sqlc.RestoreNotionIndexParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Info: string(raw), Unchanged: true}); e != nil {
				return e
			}
			return finish(ctx, q, j, nil)
		case "parsing":
			if d.Status == "indexing" {
				return domain.ErrIndexChanged
			}
			delete(d.Source.Info, domain.NotionRecoverable)
			delete(d.Source.Info, domain.NotionPending)
			raw, e := json.Marshal(d.Source.Info)
			if e != nil {
				return e
			}
			err = q.ParsingDocument(ctx, sqlc.ParsingDocumentParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Info: string(raw)})
		case "splitting":
			if d.Status != "parsing" {
				return domain.ErrIndexChanged
			}
			if d.Source.Type == "notion_import" && step.Version != "" {
				d.Source.Info[domain.NotionPending] = step.Version
			}
			raw, e := json.Marshal(d.Source.Info)
			if e != nil {
				return e
			}
			err = q.SplittingDocument(ctx, sqlc.SplittingDocumentParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Info: string(raw)})
		case "indexing":
			if d.Status == "indexing" {
				return promote(ctx, q, j, "refresh", object{"initial": true, "batch": d.Batch})
			}
			if d.Status != "splitting" {
				return domain.ErrIndexChanged
			}
			return s.stageSegments(ctx, q, j, d, step.Chunks)
		default:
			return domain.ErrIndexChanged
		}
		if err != nil {
			return err
		}
		next, err = readIndexSource(ctx, q, j.Scope(), j.Document, "")
		return err
	})
	return next, err
}

func (s *Store) stageSegments(ctx context.Context, q *sqlc.Queries, j domain.Job, d domain.IndexSource, chunks []domain.IndexChunk) error {
	if len(chunks) == 0 {
		return domain.ErrNoChunks
	}
	inputs := make([]domain.SegmentInput, len(chunks))
	words, tokens := 0, 0
	for i, v := range chunks {
		if v.Content == nil || *v.Content == "" || v.Tokens < 0 {
			return domain.ErrNoChunks
		}
		words += utf8.RuneCountInString(*v.Content)
		tokens += v.Tokens
		if words > math.MaxInt32 || tokens > math.MaxInt32 {
			return domain.Invalid("Document is too large.")
		}
		inputs[i] = v.SegmentInput
	}
	k, err := s.index(ctx, q, j.Tenant, j.Dataset)
	if err != nil {
		return err
	}
	old, err := q.DocumentCleanupScope(ctx, sqlc.DocumentCleanupScopeParams{Tenant: j.Tenant, Dataset: j.Dataset, Ids: []string{j.Document}})
	if err != nil {
		return err
	}
	if len(old) != 1 {
		return domain.ErrDocument
	}
	if err = q.RemoveIndexSegments(ctx, sqlc.RemoveIndexSegmentsParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document}); err != nil {
		return err
	}
	ref := domain.SegmentRef{Scope: j.Scope(), Document: j.Document}
	ref.Account = d.Actor
	ids, _, err := insertSegments(ctx, q, ref, inputs)
	if err != nil {
		return err
	}
	for i, v := range chunks {
		ref.Segment = ids[i]
		for pos, child := range v.Children {
			if _, err = addChild(ctx, q, ref, child, "automatic", int32(pos+1)); err != nil {
				return err
			}
		}
	}
	var files []string
	seen := map[string]bool{}
	appendFile := func(id string) {
		if !seen[id] && uuid.Validate(id) == nil {
			seen[id] = true
			files = append(files, id)
		}
	}
	for _, id := range old[0].Files {
		appendFile(id)
	}
	pending, _ := d.Source.Info[domain.PendingFiles].([]any)
	for _, id := range pending {
		appendFile(domain.Text(id))
	}
	if len(files) > 0 {
		d.Source.Info[domain.PendingFiles] = files
	}
	raw, err := json.Marshal(d.Source.Info)
	if err != nil {
		return err
	}
	if err = q.StageIndexSegments(ctx, sqlc.StageIndexSegmentsParams{Tenant: j.Tenant, Dataset: j.Dataset, Document: j.Document, Words: int32(words), Info: string(raw)}); err != nil {
		return err
	}
	if err = refreshMetadata(ctx, q, ref.Scope, []string{j.Document}); err != nil {
		return err
	}
	return promote(ctx, q, j, "refresh", object{"initial": true, "batch": d.Batch, "nodes": old[0].Nodes, "files": files, "collection": k.Collection, "backend": k.Backend, "multimodal": k.Multimodal})
}
