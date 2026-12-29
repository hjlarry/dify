package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func openWorkspace(w sqlc.OpenWorkspaceRow) domain.Workspace {
	return domain.Workspace{ID: w.ID, Name: w.Name, Status: w.Status, Role: w.Role, Current: w.Current, CreatedAt: w.CreatedAt.Time.Unix()}
}

func (s *Store) OpenMemberships(ctx context.Context, account string) ([]domain.Workspace, error) {
	rows, err := sqlc.New(s.pool).OpenMemberships(ctx, account)
	if err != nil {
		return nil, err
	}
	ws := make([]domain.Workspace, len(rows))
	for i, w := range rows {
		ws[i] = openWorkspace(sqlc.OpenWorkspaceRow(w))
	}
	return ws, nil
}

// An empty role distinguishes a present but unlinked workspace from a
// missing one. Do not return workspace metadata to a caller with no role.
func (s *Store) OpenWorkspace(ctx context.Context, account, tenant string) (domain.Workspace, error) {
	id, err := uuid.Parse(tenant)
	if err != nil {
		return domain.Workspace{}, domain.ErrOpenWorkspace
	}
	w, err := sqlc.New(s.pool).OpenWorkspace(ctx, sqlc.OpenWorkspaceParams{Account: account, Tenant: id.String()})
	if err != nil {
		return domain.Workspace{}, notFound(err, domain.ErrOpenWorkspace)
	}
	return openWorkspace(w), nil
}

func (s *Store) OpenKey(ctx context.Context, secret string) (domain.OpenKey, error) {
	if s.pool == nil {
		return domain.OpenKey{}, domain.ErrUnavailable
	}
	k, err := sqlc.New(s.pool).GetResourceKey(ctx, secret)
	if err != nil {
		return domain.OpenKey{}, notFound(err, domain.ErrOpenKeyInvalid)
	}
	return domain.OpenKey{Tenant: k.TenantID, Token: k.CredentialID}, nil
}

func (s *Store) AuthorizeKey(ctx context.Context, key domain.OpenKey, workspace, app string) (domain.OpenResourceGrant, error) {
	var g domain.OpenResourceGrant
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		p := sqlc.OpenKeyWorkspaceParams{Credential: key.Token, Tenant: key.Tenant}
		w, err := q.OpenKeyWorkspace(ctx, p)
		if err != nil {
			return notFound(err, domain.ErrOpenKeyInvalid)
		}
		if w.Status != "normal" {
			return domain.Reject(403, "forbidden", "workspace unavailable")
		}
		if workspace != "" && workspace != key.Tenant {
			return domain.ErrOpenResource
		}
		rows, err := q.OpenKeyApps(ctx, sqlc.OpenKeyAppsParams(p))
		if err != nil {
			return err
		}
		target := app == ""
		for _, r := range rows {
			g.Apps = append(g.Apps, r.ID)
			if app == r.ID && r.Enabled {
				target = true
			}
		}
		if len(rows) == 0 || !target {
			return domain.ErrOpenResource
		}
		n, err := q.UseOpenKey(ctx, sqlc.UseOpenKeyParams(p))
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrOpenKeyInvalid
		}
		g.Workspace = domain.Workspace{ID: w.ID, Name: w.Name, Status: w.Status, CreatedAt: w.CreatedAt.Time.Unix()}
		return nil
	})
	if err != nil {
		return domain.OpenResourceGrant{}, err
	}
	return g, nil
}

func (s *Store) OpenApp(ctx context.Context, app string) (domain.OpenAppTarget, error) {
	id, err := uuid.Parse(app)
	if err != nil {
		return domain.OpenAppTarget{}, domain.ErrOpenApp
	}
	r, err := sqlc.New(s.pool).OpenAppTarget(ctx, id.String())
	if err != nil {
		return domain.OpenAppTarget{}, notFound(err, domain.ErrOpenApp)
	}
	target := domain.OpenAppTarget{
		ServiceSubject: domain.ServiceSubject{AppID: r.AppID, TenantID: r.TenantID, Name: r.Name, Mode: r.Mode,
			WorkflowID: r.WorkflowID, ModelConfigID: r.ModelConfigID, MaxActiveRequests: r.MaxActiveRequests},
		AgentID: r.AgentID, Maintainer: r.OwnerID, Description: r.Description, TenantStatus: r.TenantStatus, Enabled: r.EnableApi,
	}
	if r.UpdatedAt.Valid {
		target.UpdatedAt = &r.UpdatedAt.Time
	}
	return target, nil
}

func (s *Store) OpenEndUser(ctx context.Context, tenant, app, session string) (string, error) {
	if session == "" {
		return "", domain.ErrBearerInvalid
	}
	subject, err := s.appUser(ctx, tenant, app, "openapi", session, "")
	return subject.EndUserID, err
}
