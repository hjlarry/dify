package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/cases"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

type Store struct {
	Pool    *pgxpool.Pool
	Objects blob.Store
	Limits  domain.Limits
}

func (s *Store) List(ctx context.Context, sc domain.Scope, query domain.Query) (domain.List, error) {
	tags, err := domain.Tags(query.Tags)
	if err != nil {
		return domain.List{}, err
	}
	offset := int64(query.Page-1) * int64(query.Limit)
	data, err := sqlc.New(s.Pool).WorkspaceSkills(ctx, sqlc.WorkspaceSkillsParams{Tenant: sc.Tenant, Tags: tags, Keyword: strings.TrimSpace(query.Keyword), PageLimit: int32(query.Limit), PageOffset: offset})
	if err != nil {
		return domain.List{}, err
	}
	var out domain.List
	if err = json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	out.Page, out.Limit = query.Page, query.Limit
	out.More = offset+int64(len(out.Data)) < int64(out.Total)
	return out, nil
}

func (s *Store) Tags(ctx context.Context, sc domain.Scope) ([]domain.Tag, error) {
	rows, err := sqlc.New(s.Pool).SkillTagCounts(ctx, sc.Tenant)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Tag, len(rows))
	for i, row := range rows {
		out[i] = domain.Tag{Name: row.Tag, Count: row.UsageCount}
	}
	return out, nil
}

func info(ctx context.Context, q *sqlc.Queries, tenant, id string) (domain.Skill, error) {
	if uuid.Validate(id) != nil {
		return domain.Skill{}, domain.ErrMissing
	}
	data, err := q.WorkspaceSkills(ctx, sqlc.WorkspaceSkillsParams{Tenant: tenant, Skill: id, PageLimit: 1})
	if err != nil {
		return domain.Skill{}, err
	}
	var out domain.List
	if err = json.Unmarshal(data, &out); err != nil {
		return domain.Skill{}, err
	}
	if len(out.Data) != 1 {
		return domain.Skill{}, domain.ErrMissing
	}
	return out.Data[0], nil
}

func draft(ctx context.Context, q *sqlc.Queries, tenant, id string) (domain.Draft, error) {
	meta, err := info(ctx, q, tenant, id)
	if err != nil {
		return domain.Draft{}, err
	}
	files, err := skillFiles(ctx, q, tenant, id, "")
	return domain.Draft{Skill: meta, Files: files}, err
}

func skillFiles(ctx context.Context, q *sqlc.Queries, tenant, id, path string) ([]domain.File, error) {
	data, err := q.SkillFiles(ctx, sqlc.SkillFilesParams{Tenant: tenant, Skill: id, FilterPath: path})
	if err != nil {
		return nil, err
	}
	var files []domain.File
	err = json.Unmarshal(data, &files)
	return files, err
}

func (s *Store) Draft(ctx context.Context, sc domain.Scope, id string) (domain.Draft, error) {
	var out domain.Draft
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		out, err = draft(ctx, sqlc.New(tx), sc.Tenant, id)
		return err
	})
	return out, err
}

func writeError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "skill_tenant_name_unique" {
		return domain.ErrTaken
	}
	return err
}

// Acquire the tag pool before the skill row, matching the generic tag editor.
func lockTags(ctx context.Context, q *sqlc.Queries, tenant string) error {
	return q.LockTagPool(ctx, "tags:"+tenant+":skill")
}

func lock(ctx context.Context, q *sqlc.Queries, sc domain.Scope, id string) error {
	if uuid.Validate(id) != nil {
		return domain.ErrMissing
	}
	_, err := q.LockSkill(ctx, sqlc.LockSkillParams{Skill: id, Tenant: sc.Tenant})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrMissing
	}
	return err
}

func saveTags(ctx context.Context, q *sqlc.Queries, sc domain.Scope, id string, values []string) error {
	tags, err := domain.Tags(values)
	if err != nil {
		return err
	}
	if err = q.ClearSkillTags(ctx, sqlc.ClearSkillTagsParams{Tenant: sc.Tenant, Skill: id}); err != nil || len(tags) == 0 {
		return err
	}
	rows, err := q.ListTags(ctx, sqlc.ListTagsParams{Tenant: sc.Tenant, Kind: "skill"})
	if err != nil {
		return err
	}
	byName := map[string]string{}
	fold := cases.Fold()
	for _, r := range rows {
		byName[fold.String(r.Name)] = r.ID
	}
	var ids []string
	for _, tag := range tags {
		key := byName[fold.String(tag)]
		if key == "" {
			key, err = q.InsertTag(ctx, sqlc.InsertTagParams{Tenant: sc.Tenant, Kind: "skill", Name: tag, Account: sc.Account})
			if err != nil {
				return err
			}
		}
		ids = append(ids, key)
	}
	return q.BindTags(ctx, sqlc.BindTagsParams{Tenant: sc.Tenant, Account: sc.Account, Target: id, Tags: ids, Kind: "skill"})
}

func saveFiles(ctx context.Context, q *sqlc.Queries, id string, files []domain.File) error {
	if err := q.ClearSkillFiles(ctx, id); err != nil || len(files) == 0 {
		return err
	}
	return insertFiles(ctx, q, id, files)
}

func insertFiles(ctx context.Context, q *sqlc.Queries, id string, files []domain.File) error {
	for i := range files {
		key := uuid.NewString()
		files[i].ID = &key
	}
	data, err := json.Marshal(files)
	if err != nil {
		return err
	}
	return q.InsertSkillFiles(ctx, sqlc.InsertSkillFilesParams{Skill: id, Files: data})
}

func insert(ctx context.Context, q *sqlc.Queries, sc domain.Scope, d domain.Draft) error {
	if err := lockTags(ctx, q, sc.Tenant); err != nil {
		return err
	}
	if _, err := availableNames(ctx, q, sc.Tenant); err != nil {
		return err
	}
	return insertLocked(ctx, q, sc, d)
}

func availableNames(ctx context.Context, q *sqlc.Queries, tenant string) ([]string, error) {
	names, err := q.SkillNames(ctx, sqlc.SkillNamesParams{Tenant: tenant})
	if err != nil {
		return nil, err
	}
	if len(names) >= 500 {
		return nil, domain.ErrLimit
	}
	return names, nil
}
func insertLocked(ctx context.Context, q *sqlc.Queries, sc domain.Scope, d domain.Draft) error {
	if err := q.InsertSkill(ctx, sqlc.InsertSkillParams{Skill: d.ID, Tenant: sc.Tenant, Account: sc.Account, Name: d.Name, DisplayName: d.Display, Icon: d.Icon, Description: d.Description, Manual: d.Manual}); err != nil {
		return writeError(err)
	}
	if err := saveTags(ctx, q, sc, d.ID, d.Tags); err != nil {
		return err
	}
	return saveFiles(ctx, q, d.ID, d.Files)
}

func update(ctx context.Context, q *sqlc.Queries, sc domain.Scope, s domain.Skill) error {
	n, err := q.UpdateSkill(ctx, sqlc.UpdateSkillParams{Tenant: sc.Tenant, Account: sc.Account, Skill: s.ID, Name: s.Name, DisplayName: s.Display, Icon: s.Icon, Description: s.Description, Manual: s.Manual, Published: s.Published})
	if err != nil {
		return writeError(err)
	}
	if n != 1 {
		return domain.ErrMissing
	}
	return nil
}

func (s *Store) Create(ctx context.Context, sc domain.Scope, in domain.Create) (domain.Draft, error) {
	d, err := domain.NewDraft(in)
	if err != nil {
		return domain.Draft{}, err
	}
	var out domain.Draft
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := insert(ctx, q, sc, d); err != nil {
			return err
		}
		var err error
		out, err = draft(ctx, q, sc.Tenant, d.ID)
		return err
	})
	return out, err
}

func (s *Store) Edit(ctx context.Context, sc domain.Scope, id string, patch domain.Metadata) (domain.Skill, error) {
	var out domain.Skill
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if patch.Tags != nil {
			if err := lockTags(ctx, q, sc.Tenant); err != nil {
				return err
			}
		}
		if err := lock(ctx, q, sc, id); err != nil {
			return err
		}
		d, err := draft(ctx, q, sc.Tenant, id)
		if err != nil {
			return err
		}
		if err = d.CheckRevision(patch.Expected); err != nil {
			return err
		}
		if patch.Display != nil {
			d.Display = *patch.Display
			for _, f := range d.Files {
				if f.Path != domain.Readme || f.Content == nil {
					continue
				}
				text, err := d.WithDisplayName(*f.Content)
				if err != nil {
					return err
				}
				if err = q.UpdateSkillMarkdown(ctx, sqlc.UpdateSkillMarkdownParams{Skill: id, Content: text, Digest: domain.Digest([]byte(text)), Bytes: int64(len(text))}); err != nil {
					return err
				}
			}
		}
		if patch.Icon != nil {
			d.Icon = *patch.Icon
		}
		if patch.Tags != nil {
			if err = saveTags(ctx, q, sc, id, patch.Tags); err != nil {
				return err
			}
		}
		if err = update(ctx, q, sc, d.Skill); err != nil {
			return err
		}
		out, err = info(ctx, q, sc.Tenant, id)
		return err
	})
	return out, err
}

func (s *Store) Duplicate(ctx context.Context, sc domain.Scope, id string) (domain.Draft, error) {
	var out domain.Draft
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lockTags(ctx, q, sc.Tenant); err != nil {
			return err
		}
		if err := lock(ctx, q, sc, id); err != nil {
			return err
		}
		source, err := draft(ctx, q, sc.Tenant, id)
		if err != nil {
			return err
		}
		names, err := availableNames(ctx, q, sc.Tenant)
		if err != nil {
			return err
		}
		d, err := source.Duplicate(names)
		if err != nil {
			return err
		}
		if err = insertLocked(ctx, q, sc, d); err != nil {
			return err
		}
		out, err = draft(ctx, q, sc.Tenant, d.ID)
		return err
	})
	return out, err
}

func (s *Store) Delete(ctx context.Context, sc domain.Scope, id string, confirmation *string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lockTags(ctx, q, sc.Tenant); err != nil {
			return err
		}
		if err := lock(ctx, q, sc, id); err != nil {
			return err
		}
		meta, err := info(ctx, q, sc.Tenant, id)
		if err != nil {
			return err
		}
		if meta.References > 0 && (confirmation == nil || *confirmation != meta.Display) {
			return &domain.Failure{Status: 409, Code: "skill_delete_confirmation_required", Message: "skill is referenced and requires name confirmation"}
		}
		if err = q.ClearSkillTags(ctx, sqlc.ClearSkillTagsParams{Tenant: sc.Tenant, Skill: id}); err != nil {
			return err
		}
		if err = q.ClearSkillFiles(ctx, id); err != nil {
			return err
		}
		// Other drafts may share the same immutable tool files.
		n, err := q.DeleteSkill(ctx, sqlc.DeleteSkillParams{Tenant: sc.Tenant, Skill: id})
		if err == nil && n == 0 {
			return domain.ErrMissing
		}
		return err
	})
}
