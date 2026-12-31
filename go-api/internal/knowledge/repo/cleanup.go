package repo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

const opaqueLimit = 16 << 20

var canonicalReference = regexp.MustCompile(`dify-file-ref:[A-Za-z0-9_-]+={0,2}`)

func referencedUpload(ref string) string {
	raw, encoded := strings.CutPrefix(ref, "dify-file-ref:")
	if !encoded {
		return strings.ToLower(ref)
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(raw, "="))
	var record struct {
		ID string `json:"record_id"`
	}
	if err != nil || json.Unmarshal(b, &record) != nil {
		return ""
	}
	return strings.ToLower(record.ID)
}

func (s *Store) unowned(ctx context.Context, q *sqlc.Queries, tenant, app string, ids []string) ([]string, error) {
	rows, err := q.LockCleanupUploads(ctx, sqlc.LockCleanupUploadsParams{Tenant: tenant, App: app, Files: ids})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	if app == "" {
		if err = q.DeferUpgradeCleanup(ctx, sqlc.DeferUpgradeCleanupParams{Tenant: tenant, Files: ids}); err != nil {
			return nil, err
		}
	}
	overflow, err := q.FileHistoryOverflow(ctx, tenant)
	if err != nil || overflow {
		return nil, err
	}
	objects := make(map[string]string, len(rows))
	var locked []string
	for _, row := range rows {
		u := domain.Upload{Tenant: tenant, ID: row.ID, Key: row.ObjectKey}
		if u.Readable() && row.StorageType == s.Objects.Kind() {
			objects[u.ID] = u.Key
			locked = append(locked, u.ID)
		}
	}
	remove, err := s.withoutOwners(ctx, q, tenant, locked, objects, onlineScan)
	if err != nil || len(remove) == 0 {
		return nil, err
	}
	paths := make([]string, len(remove))
	for i, id := range remove {
		paths[i] = objects[id]
	}
	n, err := q.RemoveCleanupUploads(ctx, sqlc.RemoveCleanupUploadsParams{Tenant: tenant, Files: remove})
	if err != nil {
		return nil, err
	}
	if n != int64(len(remove)) {
		return nil, domain.ErrIndexChanged
	}
	return paths, nil
}

var errIncompleteOwnerScan = errors.New("incomplete upload owner scan")

type uploadScan int

const (
	onlineScan uploadScan = iota
	previewOrphans
	confirmOrphans
)

// Use one registry for bounded online reclamation and full-history operator
// scans. Only a preview can look past links to messages that no longer exist.
func (s *Store) withoutOwners(ctx context.Context, q *sqlc.Queries, tenant string, ids []string, objects map[string]string, scan uploadScan) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	free, err := q.UnboundUploads(ctx, sqlc.UnboundUploadsParams{Tenant: tenant, Files: ids, IgnoreDanglingMessages: scan == previewOrphans})
	if err != nil || len(free) == 0 {
		return nil, err
	}
	refs, err := q.UploadPayloadReferences(ctx, sqlc.UploadPayloadReferencesParams{Tenant: tenant, Files: free, FullHistory: scan != onlineScan})
	if err != nil || scan == onlineScan && len(refs) > 4096 {
		return nil, err
	}
	for _, ref := range refs {
		delete(objects, referencedUpload(ref))
	}
	if len(objects) == 0 {
		return nil, nil
	}
	// Workflows also own immutable offloaded values and unresumed pauses.
	// An incomplete scan can only retain a candidate, never release it.
	keys, err := q.OpaqueFileOwners(ctx, tenant)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		data, err := s.Objects.Read(ctx, key, opaqueLimit)
		if err != nil {
			if scan != onlineScan && ctx.Err() == nil {
				return nil, errIncompleteOwnerScan
			}
			return nil, ctx.Err()
		}
		for _, ref := range canonicalReference.FindAll(data, -1) {
			delete(objects, referencedUpload(string(ref)))
		}
		data = bytes.ToLower(data)
		for id, path := range objects {
			if bytes.Contains(data, []byte(id)) || bytes.Contains(data, []byte(strings.ToLower(path))) {
				delete(objects, id)
			}
		}
		if len(objects) == 0 {
			return nil, nil
		}
	}

	var remove []string
	for _, id := range free {
		if _, ok := objects[id]; ok {
			remove = append(remove, id)
		}
	}
	return remove, nil
}

// DetachUploads commits the exact object keys to the leased job alongside the
// metadata delete. Replaying after a crash never derives keys from missing rows.
func (s *Store) DetachUploads(ctx context.Context, j domain.Job) ([]string, error) {
	if j.Kind != "files" {
		return nil, domain.ErrLease
	}
	var paths []string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lockJob(ctx, q, j); err != nil {
			return err
		}
		raw, err := q.ReadFileCleanup(ctx, sqlc.ReadFileCleanupParams{Tenant: j.Tenant, JobID: j.ID})
		if err != nil {
			return err
		}
		j.Details = nil
		if err = json.Unmarshal(raw, &j.Details); err != nil {
			return err
		}
		if j.Details["detached"] == true {
			paths = j.IDs("objects")
			return nil
		}
		ids := j.IDs("files")
		ids = slices.DeleteFunc(ids, func(id string) bool { return uuid.Validate(id) != nil })
		if len(ids) > 0 {
			paths, err = s.unowned(ctx, q, j.Tenant, "", ids)
			if err != nil {
				return err
			}
		}
		if j.Details["keyword"] == true {
			_, err = q.LockKnowledgeDataset(ctx, sqlc.LockKnowledgeDatasetParams{Tenant: j.Tenant, Dataset: j.Dataset})
			if errors.Is(err, pgx.ErrNoRows) {
				paths = append(paths, keyword.ObjectKey(j.Tenant, j.Dataset))
			} else if err != nil {
				return err
			}
		}
		details, err := json.Marshal(object{"detached": true, "objects": paths})
		if err != nil {
			return err
		}
		return leased(q.StoreFileCleanup(ctx, sqlc.StoreFileCleanupParams{JobID: j.ID, Tenant: j.Tenant, Lease: j.Lease, Details: details}))
	})
	if err != nil {
		return nil, err
	}
	for _, key := range paths {
		if !domain.UploadKey(j.Tenant, key) && key != keyword.ObjectKey(j.Tenant, j.Dataset) {
			return nil, domain.ErrFile
		}
	}
	return paths, nil
}

func (s *Store) QueueDeferredUpgradeCleanup(ctx context.Context) error {
	_, err := sqlc.New(s.Pool).QueueDeferredUpgradeCleanup(ctx, 100)
	return err
}

// Only the old SQL cache is eligible. Do not remove vector records.
func (s *Store) PruneLegacyEmbeddings(ctx context.Context, cutoff time.Time) error {
	q := sqlc.New(s.Pool)
	for {
		n, err := q.DeleteLegacyEmbeddings(ctx, pgtype.Timestamp{Time: cutoff.UTC(), Valid: true})
		if err != nil || n == 0 {
			return err
		}
	}
}

// DetachFormUploads shares the caller's transaction, so references removed
// with a conversation are no longer visible to the ownership scan. A form
// can be completed by either a workspace member or an app end user.
func (s *Store) DetachFormUploads(ctx context.Context, tx pgx.Tx, tenant, app string, files []string) ([]string, error) {
	q := sqlc.New(tx)
	members, err := s.unowned(ctx, q, tenant, "", files)
	if err != nil {
		return nil, err
	}
	users, err := s.unowned(ctx, q, tenant, app, files)
	if err != nil {
		return nil, err
	}
	return append(members, users...), nil
}

func (s *Store) PendingDatasetJobs(ctx context.Context) (int64, error) {
	return sqlc.New(s.Pool).PendingDatasetJobs(ctx)
}
