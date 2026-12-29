package repo

import (
	"context"
	"errors"
	"path"
	"reflect"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func (s *Store) archive(ctx context.Context, sc domain.Scope, d domain.Draft) ([]byte, domain.Manifest, error) {
	return d.Archive(s.Limits, func(id string) ([]byte, error) { return s.content(ctx, sc.Tenant, id, false) })
}

func (s *Store) ExportDraft(ctx context.Context, sc domain.Scope, id string) (string, []byte, error) {
	d, err := s.Draft(ctx, sc, id)
	if err != nil {
		return "", nil, err
	}
	data, _, err := s.archive(ctx, sc, d)
	return d.Name + ".zip", data, err
}

// Read back the file before reusing it. The draft's hash was supplied by the
// editor and is insufficient proof that the referenced object still matches.
func (s *Store) reusable(ctx context.Context, sc domain.Scope, prior []domain.File, p domain.Package) (map[string]string, error) {
	wanted := make(map[string]int64, len(p.Payloads))
	for _, f := range p.Files {
		if _, ok := p.Payloads[f.Path]; ok {
			wanted[*f.Hash] = *f.Size
		}
	}
	ids := make(map[string]string)
	for _, f := range prior {
		if f.Tool == nil || f.Hash == nil || f.Size == nil {
			continue
		}
		hash := *f.Hash
		size, ok := wanted[hash]
		if !ok || size != *f.Size || ids[hash] != "" {
			continue
		}
		data, err := s.content(ctx, sc.Tenant, *f.Tool, false)
		if errors.Is(err, missingPayload) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if int64(len(data)) == size && domain.Digest(data) == hash {
			ids[hash] = *f.Tool
		}
	}
	return ids, nil
}

// Object I/O finishes before taking a database lock. Compare the actual
// source tree because clients only observe whole-second updated_at values.
// A parallel publish may change the latest pointer without editing the tree.
func lockSource(ctx context.Context, q *sqlc.Queries, sc domain.Scope, prior domain.Draft) (domain.Skill, error) {
	if err := lock(ctx, q, sc, prior.ID); err != nil {
		return domain.Skill{}, err
	}
	d, err := draft(ctx, q, sc.Tenant, prior.ID)
	if err != nil {
		return domain.Skill{}, err
	}
	if prior.Name != d.Name || prior.Display != d.Display || prior.Description != d.Description || prior.Manual != d.Manual || !reflect.DeepEqual(prior.Files, d.Files) {
		return domain.Skill{}, &domain.Failure{Status: 409, Code: "skill_conflict", Message: "skill has been modified by another user", Details: map[string]any{"expected_updated_at": prior.Updated, "current_updated_at": d.Updated}}
	}
	return d.Skill, nil
}

func (s *Store) Import(ctx context.Context, sc domain.Scope, data []byte) (domain.Draft, error) {
	p, err := domain.ReadPackage(data, s.Limits)
	if err != nil {
		return domain.Draft{}, err
	}
	return s.storePackage(ctx, sc, p, domain.Draft{})
}

func (s *Store) Overwrite(ctx context.Context, sc domain.Scope, id string, expected *int64, data []byte) (domain.Draft, error) {
	prior, err := s.Draft(ctx, sc, id)
	if err != nil {
		return domain.Draft{}, err
	}
	if err = prior.CheckRevision(expected); err != nil {
		return domain.Draft{}, err
	}
	p, err := domain.ReadPackage(data, s.Limits)
	if err != nil {
		return domain.Draft{}, err
	}
	if p.Name != prior.Name {
		e := domain.Fail("skill_name_mismatch", "skill package name does not match the existing skill")
		e.Details = map[string]any{"expected": prior.Name, "got": p.Name}
		return domain.Draft{}, e
	}
	return s.storePackage(ctx, sc, p, prior)
}

func (s *Store) storePackage(ctx context.Context, sc domain.Scope, p domain.Package, prior domain.Draft) (out domain.Draft, err error) {
	ids, err := s.reusable(ctx, sc, prior.Files, p)
	if err != nil {
		return out, err
	}
	var pending []Upload
	defer func() {
		if err != nil && len(pending) > 0 {
			s.discard(ctx, sc.Tenant, pending)
		}
	}()
	for i := range p.Files {
		f := &p.Files[i]
		b, ok := p.Payloads[f.Path]
		if !ok {
			continue
		}
		id := ids[*f.Hash]
		if id == "" {
			u, e := s.stage(ctx, sc, path.Base(f.Path), *f.Mime, b)
			if e != nil {
				return out, e
			}
			pending = append(pending, u)
			id = u.ID
		}
		f.Tool = &id
	}
	p.Files, err = domain.BuildTree(p.Files, s.Limits)
	if err != nil {
		return out, err
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		for _, u := range pending {
			if err := u.insert(ctx, q, sc); err != nil {
				return err
			}
		}
		if prior.ID == "" {
			if err := insert(ctx, q, sc, p.Draft); err != nil {
				return err
			}
		} else {
			current, err := lockSource(ctx, q, sc, prior)
			if err != nil {
				return err
			}
			current.Manual = current.Manual || current.Name != p.Name
			current.Name, current.Description, current.Display = p.Name, p.Description, p.Display
			p.ID = current.ID
			if err = update(ctx, q, sc, current); err != nil {
				return err
			}
			if err = saveFiles(ctx, q, p.ID, p.Files); err != nil {
				return err
			}
		}
		var err error
		out, err = draft(ctx, q, sc.Tenant, p.ID)
		return err
	})
	if errors.Is(err, domain.ErrTaken) {
		failure := *domain.ErrTaken
		failure.Details = map[string]any{"name": p.Name}
		err = &failure
	}
	return out, err
}
