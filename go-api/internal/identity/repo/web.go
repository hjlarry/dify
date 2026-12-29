package repo

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) WebPublication(ctx context.Context, code, app, visitor string) (domain.WebSubject, error) {
	if s.pool == nil || code == "" && app == "" || app != "" && uuid.Validate(app) != nil || strings.ContainsRune(code, 0) || !utf8.ValidString(code) || utf8.RuneCountInString(code) > 255 {
		return domain.WebSubject{}, domain.ErrWebMissing
	}
	if visitor != "" && uuid.Validate(visitor) != nil {
		return domain.WebSubject{}, domain.ErrWebUser
	}
	return webPublication(ctx, sqlc.New(s.pool), code, app, visitor)
}

func webPublication(ctx context.Context, q *sqlc.Queries, code, app, visitor string) (domain.WebSubject, error) {
	row, err := q.WebPublication(ctx, sqlc.WebPublicationParams{Code: code, App: app, Visitor: visitor})
	if err != nil {
		return domain.WebSubject{}, notFound(err, domain.ErrWebMissing)
	}
	if visitor != "" && row.Visitor == "" {
		return domain.WebSubject{}, domain.ErrWebUser
	}
	return domain.WebSubject{WebApp: domain.WebApp{
		Site: row.Site, Code: row.Code, Tenant: row.Tenant, App: row.App, Mode: row.Mode, Name: row.Name, Workflow: row.Workflow, ModelConfig: row.ModelConfig, ShowSteps: row.ShowWorkflowSteps,
	}, User: row.Visitor, Session: row.SessionID, Linked: row.Linked}, nil
}

// IssueVisitor runs after the (possibly remote) access check. Lock and
// revalidate the original site and publication before writing a guest row.
func (s *Store) IssueVisitor(ctx context.Context, site domain.WebApp, session string) (domain.WebSubject, error) {
	var subject domain.WebSubject
	if s.pool == nil || uuid.Validate(site.Site) != nil || uuid.Validate(site.Tenant) != nil || uuid.Validate(site.App) != nil {
		return subject, domain.ErrWebMissing
	}
	if _, err := domain.SessionID(session, false); err != nil {
		return subject, err
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		supplied := session != ""
		for {
			if !supplied {
				session = uuid.NewString()
			}
			if err := q.LockEndUser(ctx, site.Tenant+":"+site.App+":"+session); err != nil {
				return err
			}
			if supplied {
				break
			}
			used, err := q.WebSessionUsed(ctx, session)
			if err != nil {
				return err
			}
			if !used {
				break
			}
		}
		if _, err := q.LockWebSite(ctx, sqlc.LockWebSiteParams{Tenant: site.Tenant, App: site.App, Code: site.Code, Site: site.Site}); err != nil {
			return notFound(err, domain.ErrWebMissing)
		}
		fresh, err := webPublication(ctx, q, site.Code, site.App, "")
		if err != nil {
			return err
		}
		if fresh.Site != site.Site || fresh.Tenant != site.Tenant {
			return domain.ErrWebMissing
		}
		subject = fresh
		subject.Session = session
		if supplied {
			row, err := q.FindAppSessionUser(ctx, sqlc.FindAppSessionUserParams{Tenant: site.Tenant, App: site.App, Kind: "browser", Session: session})
			if err == nil {
				subject.User = row.ID
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		subject.User, err = q.CreateWebVisitor(ctx, sqlc.CreateWebVisitorParams{Tenant: site.Tenant, App: site.App, Session: session})
		return err
	})
	if err != nil {
		return domain.WebSubject{}, err
	}
	return subject, nil
}
