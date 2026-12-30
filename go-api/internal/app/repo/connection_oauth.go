package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

const guestCookie = "end-user."
const guestPurpose = "end_user_connection"
const guestRoute = "end_user_connection_oauth_route:"

type oauthOwner struct {
	Account *string `json:"account_id"`
	Visitor string  `json:"end_user_id"`
}

type oauthGuard struct {
	ID       string     `json:"connection_id"`
	Tenant   string     `json:"tenant_id"`
	Owner    oauthOwner `json:"owner"`
	Revision int32      `json:"revision"`
}

type oauthVisitor struct {
	connection.Guest
	Account *string `json:"account_id"`
}

type guestRouteData struct {
	Provider string `json:"provider"`
	Callback string `json:"callback_url"`
}

type guestAttempt struct {
	guestRouteData
	Context  oauthVisitor          `json:"context"`
	Client   connection.ClientRef  `json:"client"`
	Digest   string                `json:"state_digest"`
	Target   *connection.Reference `json:"target"`
	Workflow *string               `json:"target_workflow_id"`
	Name     *string               `json:"name"`
	Guard    *oauthGuard           `json:"guard"`
	Revision string                `json:"connection_revision"`
}

type guestProxy struct {
	Purpose  string       `json:"purpose"`
	Tenant   string       `json:"tenant_id"`
	Actor    string       `json:"user_id"`
	Plugin   string       `json:"plugin_id"`
	Provider string       `json:"provider"`
	Attempt  guestAttempt `json:"attempt"`
}

// A state lookup only routes the Console callback to the originating Web
// host. The opaque cookie consumes the grant exactly once on that host.
func (s *Store) SaveGuestOAuth(ctx context.Context, a connection.Attempt) (string, error) {
	if s.Cache == nil || !a.Valid() {
		return "", connection.ErrOAuth
	}
	id, _ := provider.ToolID(a.Provider)
	route := guestRouteData{Provider: a.Provider, Callback: a.Callback}
	attempt := guestAttempt{guestRouteData: route, Context: oauthVisitor{Guest: a.Guest}, Client: a.Client, Digest: a.Digest, Target: a.Target, Revision: a.Revision}
	if a.Name != "" {
		attempt.Name = &a.Name
	}
	if a.Workflow != "" {
		attempt.Workflow = &a.Workflow
	}
	if a.Guard != nil {
		attempt.Guard = &oauthGuard{ID: a.Guard.ID, Tenant: a.Guest.Tenant, Owner: oauthOwner{Visitor: a.Guest.User}, Revision: a.Guard.Revision}
	}
	encoded, err := json.Marshal(guestProxy{Purpose: guestPurpose, Tenant: a.Guest.Tenant, Actor: a.Guest.User, Plugin: id.Plugin, Provider: id.Name, Attempt: attempt})
	if err != nil {
		return "", err
	}
	target, err := json.Marshal(route)
	if err != nil {
		return "", err
	}
	nonce := uuid.NewString()
	_, err = s.Cache.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Set(ctx, s.cacheKey("oauth_proxy_context:"+nonce), encoded, provider.OAuthTTL)
		pipe.Set(ctx, s.cacheKey(guestRoute+a.Digest), target, provider.OAuthTTL)
		return nil
	})
	if err != nil {
		return "", err
	}
	return guestCookie + nonce, nil
}

func (s *Store) GuestOAuthRoute(ctx context.Context, state, name string) (string, error) {
	if state == "" || s.Cache == nil {
		return "", nil
	}
	data, err := s.Cache.Get(ctx, s.cacheKey(guestRoute+connection.StateDigest(state))).Bytes()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var r guestRouteData
	if json.Unmarshal(data, &r) != nil || r.Provider != name || !connection.CallbackURL(r.Callback, name) {
		return "", connection.ErrOAuth
	}
	return r.Callback, nil
}

func (s *Store) TakeGuestOAuth(ctx context.Context, cookie string) (connection.Attempt, error) {
	var empty connection.Attempt
	nonce, ok := strings.CutPrefix(cookie, guestCookie)
	if !ok || uuid.Validate(nonce) != nil || s.Cache == nil {
		return empty, connection.ErrOAuth
	}
	data, err := s.Cache.GetDel(ctx, s.cacheKey("oauth_proxy_context:"+nonce)).Bytes()
	if errors.Is(err, redis.Nil) {
		return empty, connection.ErrOAuth
	}
	if err != nil {
		return empty, err
	}
	var stored guestProxy
	if json.Unmarshal(data, &stored) != nil || stored.Purpose != guestPurpose {
		return empty, connection.ErrOAuth
	}
	a := stored.Attempt
	g := a.Context.Guest
	id, err := provider.ToolID(a.Provider)
	if err != nil || stored.Plugin != id.Plugin || stored.Provider != id.Name || stored.Tenant != g.Tenant || stored.Actor != g.User || a.Context.Account != nil {
		return empty, connection.ErrOAuth
	}
	out := connection.Attempt{Guest: g, Callback: a.Callback, Provider: a.Provider, Client: a.Client, Digest: a.Digest, Target: a.Target, Revision: a.Revision}
	if a.Workflow != nil {
		out.Workflow = *a.Workflow
	}
	if a.Name != nil {
		out.Name = *a.Name
	}
	if guard := a.Guard; guard != nil {
		if guard.Tenant != g.Tenant || guard.Owner.Account != nil || guard.Owner.Visitor != g.User {
			return empty, connection.ErrOAuth
		}
		out.Guard = &connection.Guard{ID: guard.ID, Revision: guard.Revision}
	}
	if !out.Valid() {
		return empty, connection.ErrOAuth
	}
	return out, nil
}
