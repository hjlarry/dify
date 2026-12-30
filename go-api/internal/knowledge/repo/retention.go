package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) InactiveDatasets(ctx context.Context, cutoff time.Time, after string) ([]domain.InactiveDataset, error) {
	rows, err := sqlc.New(s.Pool).InactiveDatasets(ctx, sqlc.InactiveDatasetsParams{Cutoff: pgtype.Timestamp{Time: cutoff.UTC(), Valid: true}, AfterID: after})
	if err != nil {
		return nil, err
	}
	keys := make([]domain.InactiveDataset, len(rows))
	for i, row := range rows {
		keys[i] = domain.InactiveDataset{Tenant: row.Tenant, ID: row.Dataset}
	}
	return keys, nil
}

func (s *Store) DisableInactiveDataset(ctx context.Context, key domain.InactiveDataset, cutoff time.Time, record bool) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.LockKnowledgeDataset(ctx, sqlc.LockKnowledgeDatasetParams{Tenant: key.Tenant, Dataset: key.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		eligible, err := q.InactiveDatasets(ctx, sqlc.InactiveDatasetsParams{Target: key.ID, Cutoff: pgtype.Timestamp{Time: cutoff.UTC(), Valid: true}})
		if err != nil || len(eligible) == 0 {
			return err
		}
		k, err := s.index(ctx, q, key.Tenant, key.ID)
		if err != nil {
			return err
		}
		rows, err := q.DocumentCleanupScope(ctx, sqlc.DocumentCleanupScopeParams{Tenant: key.Tenant, Dataset: key.ID, Ids: []string{}})
		if err != nil {
			return err
		}
		// The vector store may be shared with other datasets. Only delete
		// points we own. Keep all document, segment and upload records.
		for _, r := range rows {
			if len(r.Nodes) == 0 && (!k.Multimodal || len(r.Files) == 0) {
				continue
			}
			details := object{"auto_disable": true, "nodes": r.Nodes, "files": r.Files, "collection": k.Collection, "backend": k.Backend, "multimodal": k.Multimodal}
			if err = queue(ctx, q, domain.Scope{Tenant: key.Tenant, Dataset: key.ID}, r.Document, "purge", details); err != nil {
				return err
			}
		}
		_, err = q.DisableInactiveDocuments(ctx, sqlc.DisableInactiveDocumentsParams{Tenant: key.Tenant, Dataset: key.ID, Record: record})
		return err
	})
}

func (s *Store) PendingInactivityNotices(ctx context.Context, after string) ([]string, error) {
	return sqlc.New(s.Pool).PendingInactivityNotices(ctx, after)
}
func (s *Store) InactivityNotice(ctx context.Context, tenant string) (domain.InactivityNotice, error) {
	var n domain.InactivityNotice
	q := sqlc.New(s.Pool)
	groups, err := q.InactiveDocumentGroups(ctx, tenant)
	if err != nil {
		return n, err
	}
	for _, g := range groups {
		n.Logs = append(n.Logs, g.Logs...)
		if g.Name != "" {
			n.Documents = append(n.Documents, identity.DisabledDocuments{Dataset: g.Name, Count: len(g.Logs)})
		}
	}
	owner, err := q.InactivityNoticeOwner(ctx, tenant)
	if errors.Is(err, pgx.ErrNoRows) {
		return n, nil
	}
	n.Email, n.Language = owner.Email, owner.Language
	return n, err
}
func (s *Store) MarkInactiveNotices(ctx context.Context, tenant string, logs []string) error {
	return sqlc.New(s.Pool).MarkInactiveNotices(ctx, sqlc.MarkInactiveNoticesParams{Tenant: tenant, Logs: logs})
}
