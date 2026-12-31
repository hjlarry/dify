package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// The caller owns the app row. An upgraded workspace's current member
// supplies the language only. The audit columns come from the app.
func createSite(ctx context.Context, q *sqlc.Queries, sc domain.Scope) error {
	args := sqlc.CreateAppSiteParams{Tenant: sc.Tenant, App: sc.App, Account: sc.Account, Languages: identity.InterfaceLanguages()}
	for range 3 {
		token, err := code(16)
		if err != nil {
			return err
		}
		args.Code = token
		n, err := q.CreateAppSite(ctx, args)
		if err != nil || n == 1 {
			return err
		}
	}
	return domain.ErrForbidden
}

type SiteRepairs struct {
	Created, Skipped, Failed int
}

// RepairSites uses an exclusive cursor because sites may be intentionally
// absent and a removed workspace may never acquire a new member.
func (s *Store) RepairSites(ctx context.Context) (SiteRepairs, error) {
	var out SiteRepairs
	q := sqlc.New(s.Pool)
	after := ""
	var first error
	for {
		rows, err := q.MissingAppSites(ctx, after)
		if err != nil {
			return out, err
		}
		if len(rows) == 0 {
			return out, first
		}
		for _, row := range rows {
			after = row.App
			sc := domain.Scope{Tenant: row.Tenant, App: row.App}
			err = s.withApp(ctx, sc, func(q *sqlc.Queries, _ sqlc.LockAppRow) error {
				// Read again after locking. A second operator may have won the race.
				account, err := q.SiteRepairMember(ctx, sqlc.SiteRepairMemberParams{Tenant: sc.Tenant, App: sc.App})
				if err != nil {
					return missing(err, domain.ErrMissing)
				}
				sc.Account = account
				return createSite(ctx, q, sc)
			})
			switch {
			case err == nil:
				out.Created++
			case errors.Is(err, domain.ErrMissing):
				out.Skipped++
			case ctx.Err() != nil:
				return out, ctx.Err()
			default:
				out.Failed++
				if first == nil {
					first = fmt.Errorf("repair site for app %s: %w", sc.App, err)
				}
			}
		}
	}
}
