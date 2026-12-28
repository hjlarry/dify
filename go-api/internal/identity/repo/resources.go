package repo

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ownerTx(ctx context.Context, sub domain.ConsoleSubject, fn func(*sqlc.Queries) error) error {
	if sub.Role != "owner" {
		return domain.ErrTokenOwner
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.CheckTokenOwner(ctx, sqlc.CheckTokenOwnerParams{Tenant: sub.ID, Account: sub.AccountID}); err != nil {
			return notFound(err, domain.ErrTokenOwner)
		}
		return fn(q)
	})
}

func tokenRows(ctx context.Context, q *sqlc.Queries, tenant string, ids []string, includeSecret bool) ([]domain.TokenRow, error) {
	raw, err := q.ResourceTokenRows(ctx, sqlc.ResourceTokenRowsParams{Tenant: tenant, Ids: ids})
	if err != nil {
		return nil, err
	}
	rows := make([]domain.TokenRow, 0, len(raw))
	for _, r := range raw {
		masked := "***"
		if len(r.Token) > 12 {
			masked = r.Token[:8] + "..." + r.Token[len(r.Token)-4:]
		}
		row := domain.TokenRow{TokenID: r.TokenID, RelationID: r.RelationID, Name: r.Name, TrackID: r.TrackID, Masked: masked,
			ResourceType: r.ResourceType, ResourceID: r.ResourceID, ResourceName: r.ResourceName,
			CreatedAt: r.CreatedAt.Time.Unix(), LastUsedAt: timestamp(r.LastUsedAt)}
		if includeSecret {
			row.Token = &r.Token
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (s *Store) TokenPage(ctx context.Context, sub domain.ConsoleSubject, keyword string, page, limit int) ([]domain.TokenRow, int64, error) {
	var rows []domain.TokenRow
	var total int64
	err := s.ownerTx(ctx, sub, func(q *sqlc.Queries) error {
		matches, err := q.ResourceTokenPage(ctx, sqlc.ResourceTokenPageParams{Tenant: sub.ID, Keyword: keyword, PageSize: int32(limit), StartAt: int64(page-1) * int64(limit)})
		if err != nil {
			return err
		}
		total = matches.Total
		rows, err = tokenRows(ctx, q, sub.ID, matches.Ids, false)
		return err
	})
	return rows, total, err
}

func lockResource(ctx context.Context, q *sqlc.Queries, tenant string, r domain.Resource) error {
	var enabled bool
	var err error
	label := "App"
	if r.Type == "app" {
		enabled, err = q.LockResourceApp(ctx, sqlc.LockResourceAppParams{Tenant: tenant, Resource: r.ID})
	} else {
		label = "Knowledge base"
		enabled, err = q.LockResourceDataset(ctx, sqlc.LockResourceDatasetParams{Tenant: tenant, Resource: r.ID})
	}
	if err != nil {
		return notFound(err, domain.Reject(404, "not_found", label+" not found."))
	}
	if !enabled {
		return domain.Reject(403, "forbidden", label+" API access is not enabled.")
	}
	return nil
}

func (s *Store) SaveToken(ctx context.Context, sub domain.ConsoleSubject, id string, change domain.TokenChange) ([]domain.TokenRow, error) {
	if err := change.Normalize(); err != nil {
		return nil, err
	}
	create := id == ""
	var rows []domain.TokenRow
	err := s.ownerTx(ctx, sub, func(q *sqlc.Queries) error {
		retained := make([]string, 0, len(change.Resources))
		for _, r := range change.Resources {
			if err := lockResource(ctx, q, sub.ID, r); err != nil {
				return err
			}
			retained = append(retained, r.Type+":"+r.ID)
		}
		if create {
			id = uuid.NewString()
			err := q.InsertResourceToken(ctx, sqlc.InsertResourceTokenParams{Tenant: sub.ID, Credential: id, Name: change.Name,
				TrackID: strings.ReplaceAll(uuid.NewString(), "-", ""), Token: "sk-" + uuid.NewString(), Account: sub.AccountID})
			if err != nil {
				return err
			}
		} else {
			if _, err := q.LockResourceToken(ctx, sqlc.LockResourceTokenParams{Tenant: sub.ID, Credential: id}); err != nil {
				return notFound(err, domain.ErrTokenMissing)
			}
			if err := q.RenameResourceToken(ctx, sqlc.RenameResourceTokenParams{Tenant: sub.ID, Credential: id, Name: change.Name}); err != nil {
				return err
			}
			if err := q.PruneResourceBindings(ctx, sqlc.PruneResourceBindingsParams{Tenant: sub.ID, Credential: id, Retained: retained}); err != nil {
				return err
			}
		}
		for _, r := range change.Resources {
			err := q.BindResource(ctx, sqlc.BindResourceParams{Tenant: sub.ID, Credential: id, Relation: uuid.NewString(), Kind: r.Type, Resource: r.ID})
			if err != nil {
				return err
			}
		}
		var err error
		rows, err = tokenRows(ctx, q, sub.ID, []string{id}, create)
		if err == nil && len(rows) != len(change.Resources) {
			return domain.ErrUnavailable
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Store) RevokeToken(ctx context.Context, sub domain.ConsoleSubject, id, relation string) error {
	return s.ownerTx(ctx, sub, func(q *sqlc.Queries) error {
		if _, err := q.LockResourceToken(ctx, sqlc.LockResourceTokenParams{Tenant: sub.ID, Credential: id}); err != nil {
			return notFound(err, domain.ErrTokenMissing)
		}
		// This legacy route takes one relation ID as proof of scope; it
		// revokes the entire credential and every relation in one transaction.
		n, err := q.DeleteTokenRelations(ctx, sqlc.DeleteTokenRelationsParams{Tenant: sub.ID, Credential: id, Relation: relation})
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.Reject(404, "not_found", "Resource access token relation not found.")
		}
		return q.RevokeResourceToken(ctx, sqlc.RevokeResourceTokenParams{Tenant: sub.ID, Credential: id})
	})
}
