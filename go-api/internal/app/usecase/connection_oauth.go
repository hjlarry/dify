package usecase

import (
	"context"
	"crypto/subtle"
	"net/url"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type GuestOAuthRequest struct {
	Ref                            connection.Reference
	Connection, Name, CallbackBase string
}

type GuestAuthorization struct {
	AuthorizationURL string `json:"authorization_url"`
	ContextID        string `json:"-"`
}

func (s *Service) oauthTarget(ctx context.Context, a connection.Attempt) (personalTarget, error) {
	if a.Guard == nil {
		if a.Target == nil {
			return personalTarget{}, connection.ErrOAuth
		}
		return s.personalTarget(ctx, a.Guest, *a.Target, "oauth2")
	}
	row, err := s.Apps.PersonalConnection(ctx, a.Guest, a.Guard.ID)
	if err != nil {
		return personalTarget{}, err
	}
	if row.Guard() != *a.Guard {
		return personalTarget{}, connection.ErrConflict
	}
	if row.Info.Kind != "oauth2" || row.Source == "" {
		return personalTarget{}, connection.ErrConfiguration
	}
	old, err := s.Apps.LoadConnectionRevision(ctx, a.Guest.Tenant, a.Guest.App, a.Revision)
	if err != nil {
		return personalTarget{}, err
	}
	return s.requireProvider(ctx, old, row.Info.Provider, row.Source)
}

func (s *Service) BeginGuestOAuth(ctx context.Context, g connection.Guest, req GuestOAuthRequest) (GuestAuthorization, error) {
	var out GuestAuthorization
	a := connection.Attempt{Guest: g, Revision: req.Ref.Revision, Name: req.Name}
	var source string
	if req.Connection != "" {
		row, err := s.Apps.PersonalConnection(ctx, g, req.Connection)
		if err != nil {
			return out, err
		}
		if row.Info.Kind != "oauth2" || row.Source == "" {
			return out, connection.ErrConfiguration
		}
		guard := row.Guard()
		a.Guard = &guard
		source = row.Source
	} else {
		a.Target = &req.Ref
	}
	target, err := s.oauthTarget(ctx, a)
	if err != nil {
		return out, err
	}
	if a.Target != nil {
		source = target.requirement.OAuthSource()
		a.Workflow = target.workflow
	}
	a.Provider = target.tool.ID.String()
	a.Callback = req.CallbackBase + "/" + a.Provider + "/callback"
	if !connection.CallbackURL(a.Callback, a.Provider) {
		return out, connection.ErrOAuth
	}
	client, err := s.personalClient(ctx, g.Tenant, a.Provider, source, nil)
	if err != nil {
		return out, err
	}
	if !client.ref.In(target.current.Providers[0]) {
		return out, connection.ErrRevisionChanged
	}
	a.Client = client.ref
	address, err := s.Personal.Daemon.AuthorizationURL(ctx, client.dispatch(g, nil), s.Personal.OAuthRedirect(a.Provider, false), client.params)
	if err != nil {
		return out, connection.ErrOAuth
	}
	if _, err = s.requireProvider(ctx, target.previous, a.Provider, source); err != nil {
		return out, err
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
		return out, connection.ErrOAuth
	}
	states := u.Query()["state"]
	if len(states) != 1 || states[0] == "" {
		return out, connection.ErrOAuth
	}
	a.Digest = connection.StateDigest(states[0])
	cookie, err := s.Apps.SaveGuestOAuth(ctx, a)
	if err != nil {
		return out, err
	}
	return GuestAuthorization{AuthorizationURL: address, ContextID: cookie}, nil
}

func (s *Service) encryptGrant(ctx context.Context, tenant string, grant provider.OAuthGrant) (connection.Grant, error) {
	if len(grant.Credentials) == 0 {
		return connection.Grant{}, connection.ErrOAuth
	}
	sealed, err := s.sealConnection(ctx, tenant, grant.Credentials)
	if err != nil {
		return connection.Grant{}, err
	}
	out := connection.Grant{Sealed: sealed}
	if grant.ExpiresAt >= 0 {
		out.Expires = &grant.ExpiresAt
	}
	for _, key := range []string{"email", "name"} {
		if v, ok := grant.Metadata[key].(string); ok && v != "" {
			out.Label = &v
			break
		}
	}
	return out, nil
}

func (s *Service) CompleteGuestOAuth(ctx context.Context, name, cookie, query string) (connection.Summary, error) {
	var empty connection.Summary
	a, err := s.Apps.TakeGuestOAuth(ctx, cookie)
	if err != nil {
		return empty, err
	}
	params, err := url.ParseQuery(query)
	if name != a.Provider || err != nil || !utf8.ValidString(query) || params.Has("error") || len(params["state"]) != 1 ||
		subtle.ConstantTimeCompare([]byte(connection.StateDigest(params.Get("state"))), []byte(a.Digest)) != 1 {
		return empty, connection.ErrOAuth
	}
	if !s.Auth.Config.AnonymousEndUserAuth {
		return empty, connection.ErrLogin
	}
	g := a.Guest
	target, err := s.oauthTarget(ctx, a)
	if err != nil {
		return empty, err
	}
	if target.tool.ID.String() != name || a.Target != nil && target.requirement.OAuthSource() != a.Client.Source {
		return empty, connection.ErrConfiguration
	}
	client, err := s.personalClient(ctx, g.Tenant, name, a.Client.Source, nil)
	if err != nil {
		return empty, err
	}
	if !client.ref.In(target.current.Providers[0]) {
		return empty, connection.ErrRevisionChanged
	}
	if !a.Client.SameCredentials(client.ref) {
		return empty, connection.ErrReconnect
	}
	// A trusted upgrade may leave the contract compatible. Exchange the code
	// with the original issuer, never with the newly installed binary.
	if client.ref.Artifact != a.Client.Artifact {
		if !client.trusted {
			return empty, connection.ErrRevisionChanged
		}
		client, err = s.personalClient(ctx, g.Tenant, name, a.Client.Source, &a.Client)
		if err != nil {
			return empty, err
		}
	}
	grant, err := s.Personal.Daemon.ExchangeOAuth(ctx, client.dispatch(g, nil), s.Personal.OAuthRedirect(name, false), client.params, query)
	if err != nil || len(grant.Credentials) == 0 {
		return empty, connection.ErrOAuth
	}
	after, err := s.oauthTarget(ctx, a)
	if err != nil {
		return empty, err
	}
	a.Workflow = after.workflow
	sealed, err := s.encryptGrant(ctx, g.Tenant, grant)
	if err != nil {
		return empty, err
	}
	approval, err := s.acceptance(ctx, after.previous, after.current)
	if err != nil {
		return empty, err
	}
	return s.Apps.CommitGuestGrant(ctx, a, sealed, approval)
}
