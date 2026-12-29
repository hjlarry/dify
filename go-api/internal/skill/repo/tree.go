package repo

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

// A PATCH retains row identities for unchanged paths. A PUT replaces the
// complete tree. Both observe the revision while holding the same row lock.
func (s *Store) SaveTree(ctx context.Context, sc domain.Scope, id string, tree domain.Tree, op *domain.Operation) (domain.Draft, error) {
	var out domain.Draft
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lock(ctx, q, sc, id); err != nil {
			return err
		}
		current, err := draft(ctx, q, sc.Tenant, id)
		if err != nil {
			return err
		}
		files := tree.Files
		if op != nil {
			files, err = current.Operation(*op)
		} else {
			err = current.CheckRevision(tree.Expected)
		}
		if err != nil {
			return err
		}
		if err = s.prepare(ctx, q, sc, &current, files); err != nil {
			return err
		}
		if err = persistDraft(ctx, q, sc, current, op != nil); err != nil {
			return err
		}
		out, err = draft(ctx, q, sc.Tenant, id)
		return err
	})
	return out, err
}

func (s *Store) prepare(ctx context.Context, q *sqlc.Queries, sc domain.Scope, current *domain.Draft, files []domain.File) error {
	for i := range files {
		f := &files[i]
		if name, err := domain.Path(f.Path); err == nil && name == domain.Readme && f.Content != nil {
			content, err := current.SyncDraft(*f.Content)
			if err != nil {
				return err
			}
			f.Content = &content
		}
	}
	if len(files) > s.Limits.Entries {
		return s.Limits.TooMany()
	}
	if err := checkTools(ctx, q, sc.Tenant, files); err != nil {
		return err
	}
	files, err := domain.BuildTree(files, s.Limits)
	if err != nil {
		return err
	}

	current.Files = files
	return nil
}

func persistDraft(ctx context.Context, q *sqlc.Queries, sc domain.Scope, current domain.Draft, patch bool) error {
	id, files := current.ID, current.Files
	if err := update(ctx, q, sc, current.Skill); err != nil {
		return err
	}
	if patch {
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = f.Path
		}
		if err := q.PruneSkillFiles(ctx, sqlc.PruneSkillFilesParams{Skill: id, Remaining: paths}); err != nil {
			return err
		}
		return insertFiles(ctx, q, id, files)
	}
	return saveFiles(ctx, q, id, files)
}

// ApplyPlan rechecks the source after the model call. An invalid later
// operation must not leave a partial edit or overwrite a newer manual change.
func (s *Store) ApplyPlan(ctx context.Context, sc domain.Scope, prior domain.Draft, changes []domain.Change) (domain.Draft, error) {
	if len(changes) == 0 {
		return prior, nil
	}
	var out domain.Draft
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		meta, err := lockSource(ctx, q, sc, prior)
		if err != nil {
			return err
		}
		current := domain.Draft{Skill: meta, Files: prior.Files}
		for _, change := range changes {
			files, err := current.Operation(change.Operation())
			if err != nil {
				return err
			}
			if err = s.prepare(ctx, q, sc, &current, files); err != nil {
				return err
			}
		}
		if err = persistDraft(ctx, q, sc, current, true); err != nil {
			return err
		}
		out, err = draft(ctx, q, sc.Tenant, prior.ID)
		return err
	})
	return out, err
}
