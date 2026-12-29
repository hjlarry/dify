package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func version(row sqlc.SkillVersionsRow) domain.Version {
	v := domain.Version{ID: row.ID, SkillID: row.SkillID, Number: row.VersionNumber,
		VersionEdit: domain.VersionEdit{Name: row.VersionName, Note: row.PublishNote},
		Hash:        row.HashCode, Size: row.ArchiveSize, PublisherName: row.PublisherName, Latest: row.Latest, Created: row.Created}
	if row.Publisher != "" {
		v.Publisher = &row.Publisher
	}
	return v
}

func versionRow(ctx context.Context, q *sqlc.Queries, sc domain.Scope, id, version string) (sqlc.SkillVersionsRow, error) {
	if version == "" {
		return sqlc.SkillVersionsRow{}, domain.ErrVersion
	}
	rows, err := q.SkillVersions(ctx, sqlc.SkillVersionsParams{Tenant: sc.Tenant, Skill: id, Version: version})
	if err != nil {
		return sqlc.SkillVersionsRow{}, err
	}
	if len(rows) == 0 {
		return sqlc.SkillVersionsRow{}, domain.ErrVersion
	}
	return rows[0], nil
}

func (s *Store) Versions(ctx context.Context, sc domain.Scope, id string) ([]domain.Version, error) {
	q := sqlc.New(s.Pool)
	if _, err := info(ctx, q, sc.Tenant, id); err != nil {
		return nil, err
	}
	rows, err := q.SkillVersions(ctx, sqlc.SkillVersionsParams{Tenant: sc.Tenant, Skill: id})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Version, len(rows))
	for i, row := range rows {
		out[i] = version(row)
	}
	return out, nil
}

// Publish stages the immutable archive first. The skill row serializes number
// allocation, insertion, and the latest pointer, including concurrent releases.
func (s *Store) Publish(ctx context.Context, sc domain.Scope, id string, in domain.VersionEdit) (domain.Version, error) {
	var out domain.Version
	if err := in.Normalize(); err != nil {
		return out, err
	}
	prior, err := s.Draft(ctx, sc, id)
	if err != nil {
		return out, err
	}
	d := prior
	if err = d.PreparePublish(); err != nil {
		return out, err
	}
	data, m, err := s.archive(ctx, sc, d)
	if err != nil {
		return out, err
	}
	manifest, err := json.Marshal(m)
	if err != nil {
		return out, err
	}
	u, err := s.stage(ctx, sc, d.Name+".zip", "application/zip", data)
	if err != nil {
		return out, err
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		current, err := lockSource(ctx, q, sc, prior)
		if err != nil {
			return err
		}
		if err = u.insert(ctx, q, sc); err != nil {
			return err
		}
		n, err := q.NextSkillVersion(ctx, id)
		if err != nil {
			return err
		}
		hash := domain.Digest([]byte(fmt.Sprintf("%s:%d:%s", id, n, u.Hash)))
		vid := uuid.NewString()
		if err = q.AddSkillVersion(ctx, sqlc.AddSkillVersionParams{Version: vid, Skill: id, Number: n, VersionName: in.Name, Note: in.Note, Manifest: string(manifest), ArchiveID: u.ID, HashCode: hash, Size: int64(u.Size), Account: sc.Account}); err != nil {
			return err
		}
		current.Published = &vid
		current.Name, current.Description, current.Display, current.Manual = d.Name, d.Description, d.Display, d.Manual
		if err = update(ctx, q, sc, current); err != nil {
			return err
		}
		row, err := versionRow(ctx, q, sc, id, vid)
		if err != nil {
			return err
		}
		out = version(row)
		// The publish response lacks the account enrichment used by history reads.
		out.PublisherName = nil
		return nil
	})
	if err != nil {
		s.discard(ctx, sc.Tenant, []Upload{u})
	}
	return out, err
}

// An empty version requests the published archive by its stable skill name.
func (s *Store) archived(ctx context.Context, sc domain.Scope, id, vid string) (domain.Version, string, []byte, error) {
	q := sqlc.New(s.Pool)
	meta, err := info(ctx, q, sc.Tenant, id)
	if err != nil {
		return domain.Version{}, "", nil, err
	}
	latest := vid == ""
	if latest {
		if meta.Published == nil {
			return domain.Version{}, "", nil, domain.ErrUnpublished
		}
		vid = *meta.Published
	}
	row, err := versionRow(ctx, q, sc, id, vid)
	if latest && errors.Is(err, domain.ErrVersion) {
		return domain.Version{}, "", nil, &domain.Failure{Status: 404, Code: "skill_not_published", Message: "skill published version is missing"}
	}
	if err != nil {
		return domain.Version{}, "", nil, err
	}
	name := meta.Name
	if !latest {
		name += fmt.Sprintf("-v%d", row.VersionNumber)
	}
	data, err := s.content(ctx, sc.Tenant, row.ArchiveID, true)
	return version(row), name + ".zip", data, err
}

func (s *Store) ExportVersion(ctx context.Context, sc domain.Scope, id, vid string) (string, []byte, error) {
	_, name, data, err := s.archived(ctx, sc, id, vid)
	return name, data, err
}

func (s *Store) Version(ctx context.Context, sc domain.Scope, id, vid string) (domain.VersionDetail, error) {
	v, _, data, err := s.archived(ctx, sc, id, vid)
	if err != nil {
		return domain.VersionDetail{}, err
	}
	p, err := domain.VersionFiles(data, s.Limits, "")
	return domain.VersionDetail{Version: v, Files: p.Files}, err
}

type DeletedVersion struct {
	ID      string  `json:"id"`
	Deleted bool    `json:"deleted"`
	Latest  *string `json:"latest_published_version_id"`
}

func (s *Store) EditVersion(ctx context.Context, sc domain.Scope, id, vid string, in domain.VersionEdit) (domain.Version, error) {
	var out domain.Version
	if err := in.Normalize(); err != nil {
		return out, err
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lock(ctx, q, sc, id); err != nil {
			return err
		}
		n, err := q.EditSkillVersion(ctx, sqlc.EditSkillVersionParams{Skill: id, Version: vid, VersionName: in.Name, Note: in.Note})
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrVersion
		}
		row, err := versionRow(ctx, q, sc, id, vid)
		if err == nil {
			out = version(row)
		}
		return err
	})
	return out, err
}

func (s *Store) DeleteVersion(ctx context.Context, sc domain.Scope, id, vid string) (DeletedVersion, error) {
	var out DeletedVersion
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lock(ctx, q, sc, id); err != nil {
			return err
		}
		meta, err := info(ctx, q, sc.Tenant, id)
		if err != nil {
			return err
		}
		n, err := q.RemoveSkillVersion(ctx, sqlc.RemoveSkillVersionParams{Skill: id, Version: vid})
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrVersion
		}
		if meta.Published != nil && *meta.Published == vid {
			previous, err := q.LastSkillVersion(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				meta.Published = nil
			} else if err != nil {
				return err
			} else {
				meta.Published = &previous
			}
			if err = update(ctx, q, sc, meta); err != nil {
				return err
			}
		}
		out = DeletedVersion{ID: vid, Deleted: true, Latest: meta.Published}
		return nil
	})
	return out, err
}

func (s *Store) Restore(ctx context.Context, sc domain.Scope, id, vid string) (domain.Draft, error) {
	prior, err := s.Draft(ctx, sc, id)
	if err != nil {
		return domain.Draft{}, err
	}
	row, err := versionRow(ctx, sqlc.New(s.Pool), sc, id, vid)
	if err != nil {
		return domain.Draft{}, err
	}
	data, err := s.content(ctx, sc.Tenant, row.ArchiveID, true)
	if err != nil {
		return domain.Draft{}, err
	}
	limits := s.Limits
	limits.Archive = max(limits.Bytes, limits.Archive)
	p, err := domain.ReadPackage(data, limits)
	if err != nil {
		return domain.Draft{}, err
	}
	// Restore applies the snapshot's frontmatter to the existing skill, falling
	// back to the current display name for older packages without an override.
	d := domain.Draft{Skill: prior.Skill, Files: p.Files}
	if err = d.PreparePublish(); err != nil {
		return domain.Draft{}, err
	}
	p.Display = d.Display
	return s.storePackage(ctx, sc, p, prior)
}

// Describe returns only public metadata and the matching release, without
// loading potentially large draft bodies or any object-store data.
func (s *Store) Describe(ctx context.Context, sc domain.Scope, id string) (domain.Skill, *domain.Version, error) {
	var meta domain.Skill
	var latest *domain.Version
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		meta, err = info(ctx, q, sc.Tenant, id)
		if err != nil || meta.Published == nil {
			return err
		}
		row, err := versionRow(ctx, q, sc, id, *meta.Published)
		if errors.Is(err, domain.ErrVersion) {
			return nil
		}
		if err != nil {
			return err
		}
		v := version(row)
		latest = &v
		return nil
	})
	return meta, latest, err
}
