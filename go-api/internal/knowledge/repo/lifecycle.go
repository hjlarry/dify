package repo

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func queue(ctx context.Context, q *sqlc.Queries, a domain.Scope, doc, kind string, details object) error {
	if details == nil {
		details = object{}
	}
	if kind != "files" && kind != "purge" {
		details["actor"] = a.Account
		if a.Service() {
			details["credential_id"] = a.Credential
			details["resource"] = a.Resource
		}
	}
	data, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = q.QueueKnowledgeWork(ctx, sqlc.QueueKnowledgeWorkParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: doc, Kind: kind, Details: data})
	return err
}

// Persist only the identifiers needed for cleanup. Never put document text,
// storage credentials or model credentials in a background task.
func (s *Store) queueRemoval(ctx context.Context, q *sqlc.Queries, a domain.Scope, ids []string) error {
	rows, err := q.DocumentCleanupScope(ctx, sqlc.DocumentCleanupScopeParams{Tenant: a.Tenant, Dataset: a.Dataset, Ids: list(ids)})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	k, err := s.index(ctx, q, a.Tenant, a.Dataset)
	if err != nil {
		return err
	}
	if err = q.RetireFailedIndexes(ctx, sqlc.RetireFailedIndexesParams{Tenant: a.Tenant, Dataset: a.Dataset, Ids: list(ids)}); err != nil {
		return err
	}
	for _, row := range rows {
		info := jsonObject([]byte(row.Source))
		pending, _ := info["_pending_upload_cleanup_ids"].([]any)
		for _, raw := range append(pending, info["upload_file_id"]) {
			if id := domain.Text(raw); uuid.Validate(id) == nil {
				row.Files = append(row.Files, id)
			}
		}
		details := object{"nodes": row.Nodes, "files": row.Files, "collection": k.Collection, "backend": k.Backend, "multimodal": k.Multimodal}
		if err = queue(ctx, q, a, row.Document, "purge", details); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) TypedMetadata(ctx context.Context, a domain.Scope, id string, m domain.TypedMetadata) error {
	if uuid.Validate(id) != nil {
		return domain.ErrDocument
	}
	fields, err := m.Filter()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return s.change(ctx, a, false, func(q *sqlc.Queries) error {
		n, err := q.SetTypedMetadata(ctx, sqlc.SetTypedMetadataParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: id, DocType: m.Type, Metadata: raw})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrDocument
		}
		return nil
	})
}

func (s *Store) ChangeDocuments(ctx context.Context, a domain.Scope, change domain.DocumentAction) error {
	ids, err := domain.UniqueIDs(change.IDs)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	return s.change(ctx, a, false, func(q *sqlc.Queries) error {
		rows, err := q.LockDocuments(ctx, sqlc.LockDocumentsParams{Tenant: a.Tenant, Dataset: a.Dataset, Ids: ids})
		if err != nil {
			return err
		}
		if change.Single && len(rows) != 1 {
			return domain.ErrDocument
		}
		if len(rows) == 0 {
			return nil
		}
		if change.Action == "delete" {
			if a.Service() && rows[0].Archived {
				return domain.ErrArchived
			}
			if err = s.queueRemoval(ctx, q, a, ids); err != nil {
				return err
			}
			_, err = q.DropDocuments(ctx, sqlc.DropDocumentsParams{Tenant: a.Tenant, Dataset: a.Dataset, Ids: ids})
			return err
		}
		for _, r := range rows {
			if err = changeDocument(ctx, q, a, r, change.Action); err != nil {
				return err
			}
		}
		return refreshMetadata(ctx, q, a, ids)
	})
}

func changeDocument(ctx context.Context, q *sqlc.Queries, a domain.Scope, r sqlc.LockDocumentsRow, action string) error {
	switch action {
	case "pause", "resume":
		if r.Archived {
			return domain.ErrArchived
		}
		pause := action == "pause"
		if pause {
			switch r.IndexingStatus {
			case "waiting", "parsing", "cleaning", "splitting", "indexing":
			default:
				return domain.IndexingError("Cannot pause completed document.")
			}
		} else if !r.Paused {
			return domain.IndexingError("Document is not in paused status.")
		}
		if err := q.SetDocumentPaused(ctx, sqlc.SetDocumentPausedParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: r.ID, Actor: a.Account, Paused: pause}); err != nil {
			return err
		}
		if !pause {
			return queue(ctx, q, a, r.ID, "ingest", nil)
		}
		return nil
	case "retry":
		if r.Archived || r.IndexingStatus != "error" {
			return nil
		}
		saved, err := q.TakeFailedIndex(ctx, sqlc.TakeFailedIndexParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: r.ID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err = q.RetryDocument(ctx, sqlc.RetryDocumentParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: r.ID, Staged: len(saved) > 0}); err != nil {
			return err
		}
		if len(saved) > 0 {
			return queue(ctx, q, a, r.ID, "refresh", jsonObject(saved))
		}
		return queue(ctx, q, a, r.ID, "ingest", nil)
	}
	before := domain.Availability{Enabled: r.Enabled, Archived: r.Archived}
	after, err := before.Change(action, r.Name, r.IndexingStatus == "completed" && r.CompletedAt.Valid)
	if err != nil || after == before {
		return err
	}
	if err = q.SetDocumentAvailability(ctx, sqlc.SetDocumentAvailabilityParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: r.ID, Actor: a.Account, Enabled: after.Enabled, Archived: after.Archived}); err != nil {
		return err
	}
	if before.Active() != after.Active() {
		return queue(ctx, q, a, r.ID, "refresh", nil)
	}
	return nil
}
