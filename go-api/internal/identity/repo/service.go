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
	DefaultPluginIDs []string
	pool             *pgxpool.Pool
	Keys             crypto.CredentialKeys
}

func New(pool *pgxpool.Pool, storagePath string) *Store {
	return &Store{pool: pool, Keys: crypto.CredentialKeys{Root: storagePath}}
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
		sub.EndUserID, err = appSessionUser(ctx, q, sub.TenantID, sub.AppID, "service-api", session, "")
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

func (s *Store) TriggerUser(ctx context.Context, tenant, app, session string) (domain.ServiceSubject, error) {
	return s.appUser(ctx, tenant, app, "trigger", session, "")
}

// For shared MCP connections only initialize supplies a client name.
// A call without initialization may look up an existing actor but never
// turn a similarly named Service API session into an MCP actor.
func (s *Store) MCPUser(ctx context.Context, tenant, app, session, client string) (domain.ServiceSubject, error) {
	if session == "" {
		return domain.ServiceSubject{}, domain.ErrAppScope
	}
	if _, err := domain.SessionID(client, false); err != nil {
		return domain.ServiceSubject{}, err
	}
	return s.appUser(ctx, tenant, app, "mcp", session, client)
}

func (s *Store) appUser(ctx context.Context, tenant, app, kind, session, client string) (domain.ServiceSubject, error) {
	if s.pool == nil {
		return domain.ServiceSubject{}, domain.ErrUnavailable
	}
	session, err := domain.SessionID(session, false)
	if err != nil {
		return domain.ServiceSubject{}, err
	}
	sub := domain.ServiceSubject{TenantID: tenant, AppID: app, SessionID: session}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockEndUser(ctx, tenant+":"+app+":"+session); err != nil {
			return err
		}
		id, err := appSessionUser(ctx, q, tenant, app, kind, session, client)
		sub.EndUserID = id
		return err
	})
	if err != nil {
		return domain.ServiceSubject{}, notFound(err, domain.ErrAppMissing)
	}
	return sub, nil
}

// The caller holds the tenant/app/session advisory lock. The legacy API
// prefers users of the requested type, then upgrades an older session in place.
func appSessionUser(ctx context.Context, q *sqlc.Queries, tenant, app, kind, session, client string) (string, error) {
	found, err := q.FindAppSessionUser(ctx, sqlc.FindAppSessionUserParams{Tenant: tenant, App: app, Kind: kind, Session: session})
	if errors.Is(err, pgx.ErrNoRows) {
		if kind == "mcp" && client == "" {
			return "", nil
		}
		return q.CreateAppSessionUser(ctx, sqlc.CreateAppSessionUserParams{ClientName: client, Tenant: tenant, App: app, Kind: kind, Session: session, Anonymous: kind == "mcp" || session == "DEFAULT-USER"})
	}
	if err != nil {
		return "", err
	}
	if found.Type != kind {
		err = q.UpgradeAppSessionUser(ctx, sqlc.UpgradeAppSessionUserParams{Tenant: tenant, App: app, EndUser: found.ID, Kind: kind})
	}
	return found.ID, err
}

func (s *Store) EndUser(ctx context.Context, sub domain.ServiceSubject, id string) (domain.ServiceEndUser, error) {
	r, err := sqlc.New(s.pool).ServiceEndUser(ctx, sqlc.ServiceEndUserParams{Tenant: sub.TenantID, App: sub.AppID, EndUser: id})
	if err != nil {
		return domain.ServiceEndUser{}, notFound(err, domain.ErrEndUserMissing)
	}
	return domain.ServiceEndUser{ID: r.ID, Tenant: r.TenantID, App: r.AppID, Type: r.Type, ExternalID: r.ExternalUserID, Name: r.Name, Anonymous: r.IsAnonymous, Session: r.SessionID, Created: r.CreatedAt.Time, Updated: r.UpdatedAt.Time}, nil
}

// PluginUser takes the persisted EndUser ID resolved by the plugin gateway.
// Keep it only when it already belongs to this App. Otherwise its ID is the
// stable session key under which this App owns the conversation.
func (s *Store) PluginUser(ctx context.Context, sub domain.ServiceSubject, actor string) (domain.ServiceSubject, error) {
	user, err := s.EndUser(ctx, sub, actor)
	if err == nil {
		sub.EndUserID, sub.SessionID = user.ID, user.Session
		return sub, nil
	}
	if !errors.Is(err, domain.ErrEndUserMissing) {
		return domain.ServiceSubject{}, err
	}
	session, err := s.appUser(ctx, sub.TenantID, sub.AppID, "service-api", actor, "")
	if err != nil {
		return domain.ServiceSubject{}, err
	}
	sub.EndUserID, sub.SessionID = session.EndUserID, session.SessionID
	return sub, nil
}
