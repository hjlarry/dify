package repo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func personalTime(t pgtype.Timestamp) *time.Time {
	if !t.Valid {
		return nil
	}
	utc := t.Time.UTC()
	return &utc
}

func (s *Store) PersonalPage(ctx context.Context, account, token string, page, limit int) ([]domain.PersonalDetails, int64, error) {
	var details []domain.PersonalDetails
	var count int64
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		if token == "" {
			count, err = q.PersonalTokenCount(ctx, account)
			if err != nil {
				return err
			}
		}
		details, err = personalRows(ctx, q, sqlc.PersonalTokenPageParams{Account: account, Token: token, PageSize: int32(limit), StartAt: int64(page-1) * int64(limit)})
		return err
	})
	return details, count, err
}

// Read only public metadata and saved references. Effective availability is
// resolved against current workspace policies outside the SQL transaction.
func personalRows(ctx context.Context, q *sqlc.Queries, args sqlc.PersonalTokenPageParams) ([]domain.PersonalDetails, error) {
	rows, err := q.PersonalTokenPage(ctx, args)
	if err != nil {
		return nil, err
	}
	if args.Token != "" && len(rows) == 0 {
		return nil, domain.ErrPersonalMissing
	}
	out := make([]domain.PersonalDetails, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, len(rows))
	lookup := make(map[string]*domain.PersonalDetails, len(rows))
	for i, r := range rows {
		status := "active"
		if r.Expired {
			status = "expired"
		}
		out[i] = domain.PersonalDetails{
			Token:     domain.PersonalToken{ID: r.ID, Name: r.Name, LastFour: r.SecretLastFour, Created: r.CreatedAt.Time.UTC(), Expires: personalTime(r.ExpiresAt), LastUsed: personalTime(r.LastUsedAt), ResourceMode: r.ResourceScopeMode, WorkspaceMode: r.WorkspaceScopeMode, Version: r.Version, Status: status},
			Resources: []domain.PersonalResource{}, Workspaces: []domain.PersonalWorkspace{},
		}
		ids[i], lookup[r.ID] = r.ID, &out[i]
	}
	resources, err := q.PersonalResourceSnapshots(ctx, sqlc.PersonalResourceSnapshotsParams{Account: args.Account, Tokens: ids})
	if err != nil {
		return nil, err
	}
	for _, r := range resources {
		item := domain.PersonalResource{PersonalRef: domain.PersonalRef{Kind: r.ResourceType, ID: r.Resource}, Tenant: r.Tenant, Workspace: r.Workspace, Name: r.DisplayNameSnapshot, Current: r.Active, Available: r.Member, Deployments: []domain.PersonalResource{}}
		if !r.Member {
			reason := "access_removed"
			item.Reason = &reason
		}
		row := lookup[r.Token]
		row.Resources = append(row.Resources, item)
	}
	workspaces, err := q.PersonalWorkspaceSnapshots(ctx, sqlc.PersonalWorkspaceSnapshotsParams{Account: args.Account, Tokens: ids})
	if err != nil {
		return nil, err
	}
	for _, w := range workspaces {
		view := domain.PersonalWorkspace{ID: w.Tenant, Name: w.Workspace, Available: w.MemberRole != ""}
		if view.Available {
			view.Role = &w.MemberRole
		} else {
			reason := "not_a_member"
			view.Reason = &reason
		}
		row := lookup[w.Token]
		row.Workspaces = append(row.Workspaces, view)
	}
	return out, nil
}

func (s *Store) RevokePersonal(ctx context.Context, account, id string) error {
	n, err := sqlc.New(s.pool).RevokePersonalToken(ctx, sqlc.RevokePersonalTokenParams{Account: account, Token: id})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrPersonalMissing
	}
	return nil
}
