package repo

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) TagPool(ctx context.Context, scope domain.Scope, id string) (string, error) {
	kind, err := sqlc.New(s.Pool).GetTagPool(ctx, sqlc.GetTagPoolParams{Tenant: scope.Tenant, Tag: id})
	return kind, missing(err, domain.ErrTagMissing)
}

func tags(ctx context.Context, q *sqlc.Queries, tenant, kind, keyword, id string) ([]domain.Tag, error) {
	rows, err := q.ListTags(ctx, sqlc.ListTagsParams{Tenant: tenant, Kind: kind, Keyword: keyword, Tag: id})
	if err != nil {
		return nil, err
	}
	items := make([]domain.Tag, 0, len(rows))
	for _, row := range rows {
		items = append(items, domain.Tag{ID: row.ID, Name: row.Name, Type: row.Type, Count: row.BindingCount})
	}
	return items, nil
}

func (s *Store) TagsFor(ctx context.Context, scope domain.Scope, kind, keyword string) ([]domain.Tag, error) {
	return tags(ctx, sqlc.New(s.Pool), scope.Tenant, kind, keyword, "")
}

// Neither names nor tag-target pairs have a unique index in the existing
// tables. Serialize writes to the same tenant and pool without schema changes.
func (s *Store) tagTx(ctx context.Context, tenant, kind string, fn func(*sqlc.Queries) error) error {
	if domain.TargetName(kind) == "" {
		return domain.ErrInvalid
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockTagPool(ctx, "tags:"+tenant+":"+kind); err != nil {
			return err
		}
		return fn(q)
	})
}
func (s *Store) SaveTag(ctx context.Context, scope domain.Scope, t domain.Tag) (domain.Tag, error) {
	var out domain.Tag
	err := s.tagTx(ctx, scope.Tenant, t.Type, func(q *sqlc.Queries) error {
		exists, err := q.DuplicateTag(ctx, sqlc.DuplicateTagParams{Tenant: scope.Tenant, Kind: t.Type, ExcludeID: t.ID, Name: t.Name})
		if err != nil {
			return err
		}
		if exists {
			return domain.ErrTagDuplicate
		}
		if t.ID == "" {
			t.ID, err = q.InsertTag(ctx, sqlc.InsertTagParams{Tenant: scope.Tenant, Kind: t.Type, Name: t.Name, Account: scope.Account})
		} else {
			_, err = q.UpdateTag(ctx, sqlc.UpdateTagParams{Tenant: scope.Tenant, Kind: t.Type, Tag: t.ID, Name: t.Name})
		}
		if err != nil {
			return err
		}
		items, err := tags(ctx, q, scope.Tenant, t.Type, "", t.ID)
		if err != nil {
			return err
		}
		if len(items) != 1 {
			return domain.ErrTagMissing
		}
		out = items[0]
		return nil
	})
	return out, err
}

func (s *Store) DeleteTag(ctx context.Context, scope domain.Scope, id, kind string) error {
	return s.tagTx(ctx, scope.Tenant, kind, func(q *sqlc.Queries) error {
		n, err := q.DeleteTag(ctx, sqlc.DeleteTagParams{Tenant: scope.Tenant, Tag: id, Kind: kind})
		if err == nil && n == 0 {
			return domain.ErrTagMissing
		}
		return err
	})
}

func (s *Store) BindTags(ctx context.Context, scope domain.Scope, b domain.Binding, remove bool) error {
	return s.tagTx(ctx, scope.Tenant, b.Kind, func(q *sqlc.Queries) error {
		present, err := q.LockTagTarget(ctx, sqlc.LockTagTargetParams{Tenant: scope.Tenant, Kind: b.Kind, Target: b.Target})
		if err != nil {
			return err
		}
		if !present {
			return identity.Reject(404, "not_found", domain.TargetName(b.Kind)+" not found")
		}
		if remove {
			return q.UnbindTags(ctx, sqlc.UnbindTagsParams{Tenant: scope.Tenant, Target: b.Target, Tags: b.IDs, Kind: b.Kind})
		}
		return q.BindTags(ctx, sqlc.BindTagsParams{Tenant: scope.Tenant, Account: scope.Account, Kind: b.Kind, Target: b.Target, Tags: b.IDs})
	})
}
