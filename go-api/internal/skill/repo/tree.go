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
		if err = checkTools(ctx, q, sc.Tenant, files); err != nil {
			return err
		}
		files, err = domain.BuildTree(files, s.Limits)
		if err != nil {
			return err
		}
		if err = update(ctx, q, sc, current.Skill); err != nil {
			return err
		}
		if op != nil {
			paths := make([]string, len(files))
			for i, f := range files {
				paths[i] = f.Path
			}
			if err = q.PruneSkillFiles(ctx, sqlc.PruneSkillFilesParams{Skill: id, Remaining: paths}); err != nil {
				return err
			}
			err = insertFiles(ctx, q, id, files)
		} else {
			err = saveFiles(ctx, q, id, files)
		}
		if err != nil {
			return err
		}
		out, err = draft(ctx, q, sc.Tenant, id)
		return err
	})
	return out, err
}
