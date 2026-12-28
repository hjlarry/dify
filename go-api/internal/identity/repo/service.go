package repo

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type Store struct {
	pool *pgxpool.Pool
	keys crypto.LocalKeys
}

func New(pool *pgxpool.Pool, storagePath string) *Store {
	return &Store{pool: pool, keys: crypto.LocalKeys{Root: storagePath}}
}

func notFound(err, missing error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return missing
	}
	return err
}

func (s *Store) Resolve(ctx context.Context, key domain.ServiceKey, endUser bool) (domain.ServiceSubject, error) {
	if s.pool == nil {
		return domain.ServiceSubject{}, domain.ErrUnavailable
	}
	q := sqlc.New(s.pool)
	sub, err := resolve(ctx, q, key, endUser)
	if err != nil {
		return domain.ServiceSubject{}, err
	}
	if !endUser {
		sub.OwnerID, err = q.FindAPIOwner(ctx, sub.TenantID)
		if err != nil {
			return domain.ServiceSubject{}, notFound(err, domain.Reject(401, "unauthorized", "Tenant owner account not found or tenant is not active."))
		}
		err = record(ctx, q, sub)
	}
	return sub, err
}

func resolve(ctx context.Context, q *sqlc.Queries, key domain.ServiceKey, endUser bool) (domain.ServiceSubject, error) {
	var sub domain.ServiceSubject
	if key.Token == "" {
		return sub, domain.ErrNoBearer
	}
	if strings.HasPrefix(key.Token, "sk-") {
		grant, err := q.GetResourceKey(ctx, key.Token)
		if err != nil {
			return sub, notFound(err, domain.ErrInvalidResourceKey)
		}
		ids, err := q.GrantedApps(ctx, sqlc.GrantedAppsParams{Tenant: grant.TenantID, Credential: grant.CredentialID, Requested: key.AppID})
		if err != nil {
			return sub, err
		}
		if len(ids) == 0 {
			return sub, domain.ErrAppScope
		}
		if len(ids) > 1 {
			return sub, domain.ErrAmbiguousApp
		}
		sub.TenantID, sub.CredentialID, sub.AppID, sub.ResourceToken = grant.TenantID, grant.CredentialID, ids[0], true
	} else {
		k, err := q.GetAppKey(ctx, key.Token)
		if err != nil {
			return sub, notFound(err, domain.ErrInvalidKey)
		}
		sub.TenantID, sub.CredentialID, sub.AppID = k.TenantID, k.CredentialID, k.AppID
	}
	app, err := q.GetAPIApp(ctx, sqlc.GetAPIAppParams{App: sub.AppID, Tenant: sub.TenantID})
	if err != nil {
		return sub, notFound(err, domain.ErrAppMissing)
	}
	switch {
	case app.Status != "normal":
		return sub, domain.Reject(403, "app_abnormal_status", "The app's status is abnormal.")
	case !app.EnableApi:
		return sub, domain.Reject(403, "app_api_disabled", "The app's API service has been disabled.")
	case app.TenantStatus == "":
		return sub, domain.Reject(403, "workspace_not_found", "Tenant does not exist.")
	case app.TenantStatus != "normal":
		return sub, domain.Reject(403, "workspace_archived", "The workspace's status is archived.")
	}
	// Only a legacy app key may have no tenant. Scope all later access with
	// the actual owner of the selected app, never a caller-supplied workspace.
	sub.TenantID, sub.Mode, sub.Name = app.TenantID, app.Mode, app.Name
	sub.MaxActiveRequests, sub.WorkflowID, sub.ModelConfigID = app.MaxActiveRequests, app.WorkflowID, app.ModelConfigID
	if endUser && sub.WorkflowID != "" {
		graph, err := q.ServicePublication(ctx, sqlc.ServicePublicationParams{Tenant: sub.TenantID, App: sub.AppID, Workflow: sub.WorkflowID})
		if err != nil {
			return sub, notFound(err, domain.ErrAppBroken)
		}
		if err = domain.CheckServiceGraph(graph); err != nil {
			return sub, err
		}
	}
	return sub, nil
}

func record(ctx context.Context, q *sqlc.Queries, s domain.ServiceSubject) error {
	if s.ResourceToken {
		return q.TouchResourceKey(ctx, sqlc.TouchResourceKeyParams{Credential: s.CredentialID, Tenant: s.TenantID})
	}
	return q.TouchAppKey(ctx, sqlc.TouchAppKeyParams{Credential: s.CredentialID, Tenant: s.TenantID, App: s.AppID})
}

func (s *Store) Provision(ctx context.Context, key domain.ServiceKey, checked domain.ServiceSubject, session string) (domain.ServiceSubject, error) {
	var result domain.ServiceSubject
	if s.pool == nil {
		return result, domain.ErrUnavailable
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		// The existing schema has no unique constraint for anonymous sessions.
		// Only contenders for this same app/session need to wait.
		if err := q.LockEndUser(ctx, checked.TenantID+":"+checked.AppID+":"+session); err != nil {
			return err
		}
		sub, err := resolve(ctx, q, key, true)
		if err != nil {
			return err
		}
		if sub.CredentialID != checked.CredentialID || sub.AppID != checked.AppID || sub.TenantID != checked.TenantID {
			return domain.ErrAppScope
		}
		found, err := q.FindServiceUser(ctx, sqlc.FindServiceUserParams{Tenant: sub.TenantID, App: sub.AppID, Session: session})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			sub.EndUserID, err = q.CreateServiceUser(ctx, sqlc.CreateServiceUserParams{Tenant: sub.TenantID, App: sub.AppID, Session: session, Anonymous: session == "DEFAULT-USER"})
		case err == nil:
			sub.EndUserID = found.ID
			if found.Type != "service-api" {
				err = q.UpgradeServiceUser(ctx, sqlc.UpgradeServiceUserParams{Tenant: sub.TenantID, App: sub.AppID, EndUser: found.ID})
			}
		}
		if err != nil {
			return err
		}
		if err := record(ctx, q, sub); err != nil {
			return err
		}
		sub.SessionID = session
		result = sub
		return nil
	})
	return result, err
}
