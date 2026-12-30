package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) StageUpload(ctx context.Context, f domain.Upload, sum string) (domain.StagedUpload, error) {
	key := domain.StageKey{Tenant: f.Tenant, Account: f.Actor, ID: uuid.NewString()}
	expires, err := sqlc.New(s.Pool).StageSpaceUpload(ctx, sqlc.StageSpaceUploadParams{Tenant: f.Tenant, Actor: f.Actor, Stage: key.ID, FileID: f.ID, ObjectKey: f.Key, Checksum: sum})
	if err != nil {
		return domain.StagedUpload{}, missing(err, domain.ErrStageMissing)
	}
	return domain.StagedUpload{StageKey: key, FileID: f.ID, Key: f.Key, Name: f.Name, Media: f.Media, Size: f.Size, Checksum: sum, Status: "uploaded", Expires: expires.Time}, nil
}

// Keep concurrent attempts from creating different remote sessions. No
// database connection is held during transfer. Database versions still
// fence writes after lease loss or a concurrent abort.
func (s *Store) WithStageClaim(ctx context.Context, key domain.StageKey, fn func(context.Context) error) error {
	id, err := uuid.Parse(key.ID)
	if err != nil {
		return domain.ErrStageMissing
	}
	lease, err := db.TryLease(ctx, s.Cache, s.Prefix+"kfs:claim:"+key.Tenant+":"+key.Account+":"+id.String(), 30*time.Second)
	if err != nil {
		return err
	}
	if lease == nil {
		return domain.ErrStageConflict
	}
	defer lease.Release()
	return fn(lease.Context)
}

func lockStaged(ctx context.Context, q *sqlc.Queries, key domain.StageKey) (domain.StagedUpload, bool, error) {
	if uuid.Validate(key.ID) != nil {
		return domain.StagedUpload{}, false, domain.ErrStageMissing
	}
	r, err := q.LockStagedUpload(ctx, sqlc.LockStagedUploadParams{Tenant: key.Tenant, Actor: key.Account, Stage: key.ID})
	if err != nil {
		return domain.StagedUpload{}, false, missing(err, domain.ErrStageMissing)
	}
	return domain.StagedUpload{StageKey: key, FileID: r.FileID, Name: r.FileName, Media: r.ContentType, Key: r.ObjectKey, Size: r.SizeBytes, Checksum: r.ChecksumSha256Base64, Expires: r.ExpiresAt.Time, Status: r.Status, Version: r.RowVersion, Control: r.Control, Remote: r.Remote, Session: r.SessionID, Asset: r.Asset, Job: r.Job}, r.Expired, nil
}
func stageStatus(ctx context.Context, q *sqlc.Queries, u domain.StagedUpload, next, reason string) error {
	n, err := q.SetStageStatus(ctx, sqlc.SetStageStatusParams{Tenant: u.Tenant, Actor: u.Account, Stage: u.ID, Control: u.Control, Version: u.Version, NextStatus: next, Reason: reason})
	if err == nil && n != 1 {
		if next == "claiming" {
			return domain.ErrStageMissing
		}
		return domain.ErrStageConflict
	}
	return err
}
func (s *Store) BeginStageClaim(ctx context.Context, key domain.StageKey, control string) (domain.StagedUpload, error) {
	var u domain.StagedUpload
	var decision error
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, expired, err := lockStaged(ctx, q, key)
		if err != nil {
			return err
		}
		if !domain.UploadKey(key.Tenant, row.Key) {
			return domain.ErrStageMissing
		}
		u = row
		var next string
		next, decision = u.NextClaim(control, expired)
		if next == "" || next == u.Status {
			return nil
		}
		if next == "claiming" {
			u.Control = control
		}
		if err := stageStatus(ctx, q, u, next, ""); err != nil {
			return err
		}
		u.Status = next
		u.Version++
		return nil
	})
	if err != nil {
		return domain.StagedUpload{}, err
	}
	return u, decision
}

func (s *Store) PrepareStage(ctx context.Context, u domain.StagedUpload, remote, session string) (domain.StagedUpload, error) {
	if uuid.Validate(session) != nil || uuid.Validate(remote) != nil {
		return u, domain.ErrStageConflict
	}
	version, err := sqlc.New(s.Pool).PrepareStageSession(ctx, sqlc.PrepareStageSessionParams{
		Tenant: u.Tenant, Actor: u.Account, Stage: u.ID, Control: u.Control, Version: u.Version, SessionID: session, Remote: remote})
	if err != nil {
		return u, missing(err, domain.ErrStageConflict)
	}
	u.Session, u.Remote, u.Version = session, remote, version
	return u, nil
}

func (s *Store) FinishStage(ctx context.Context, u domain.StagedUpload, asset, job string) (domain.StagedUpload, error) {
	if uuid.Validate(asset) != nil || uuid.Validate(job) != nil {
		return u, domain.ErrStageConflict
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, _, err := lockStaged(ctx, q, u.StageKey)
		if err != nil {
			return err
		}
		if row.Status == "claimed" && row.Control == u.Control && row.Session == u.Session {
			u = row
			return nil
		}
		n, err := q.CompleteStagedUpload(ctx, sqlc.CompleteStagedUploadParams{Tenant: u.Tenant, Actor: u.Account, Stage: u.ID, Control: u.Control, Version: u.Version, SessionID: u.Session, Remote: u.Remote, Asset: asset, Job: job})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrStageConflict
		}
		u.Status, u.Asset, u.Job = "claimed", asset, job
		u.Version++
		return nil
	})
	return u, err
}
func (s *Store) FailStage(ctx context.Context, u domain.StagedUpload, reason string) error {
	err := stageStatus(ctx, sqlc.New(s.Pool), u, "failed", reason)
	if errors.Is(err, domain.ErrStageConflict) {
		return nil
	}
	return err
}

func (s *Store) AbortStage(ctx context.Context, key domain.StageKey) (domain.StageRelease, error) {
	var release domain.StageRelease
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, _, err := lockStaged(ctx, q, key)
		if err != nil {
			return err
		}
		if ok, err := row.CanAbort(); !ok {
			return err
		}
		reason := ""
		if domain.UploadKey(key.Tenant, row.Key) {
			reason = "file_release_pending"
			release = domain.StageRelease{ID: key.ID, Key: row.Key}
		}
		return stageStatus(ctx, q, row, "aborted", reason)
	})
	return release, err
}
func (s *Store) ExpireStages(ctx context.Context, limit int32) (int, []domain.StageRelease, error) {
	q := sqlc.New(s.Pool)
	fresh, err := q.ExpireStagedUploads(ctx, limit)
	if err != nil {
		return 0, nil, err
	}
	rows, err := q.StagedFilesToRelease(ctx, sqlc.StagedFilesToReleaseParams{Fresh: fresh, BatchSize: limit + int32(len(fresh))})
	if err != nil {
		return len(fresh), nil, err
	}
	var files []domain.StageRelease
	for _, r := range rows {
		if domain.UploadKey(r.Tenant, r.ObjectKey) {
			files = append(files, domain.StageRelease{ID: r.Stage, Key: r.ObjectKey})
		}
	}
	return len(fresh), files, nil
}
func (s *Store) ReleasedStages(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return sqlc.New(s.Pool).ClearStageReleases(ctx, ids)
}
