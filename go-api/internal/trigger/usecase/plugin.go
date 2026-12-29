package usecase

import (
	"context"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
)

type TriggerClient interface {
	TriggerProvider(context.Context, string, provider.ID) (provider.TriggerProvider, error)
	Trigger(context.Context, provider.TriggerRequest) (provider.Object, error)
}

type Subscriptions interface {
	Endpoint(context.Context, string) (domain.Subscription, error)
	Accept(context.Context, domain.Callback) error
	Callback(context.Context, string, string, bool) (domain.Callback, error)
}

type PluginListener interface {
	NotifyPlugin(context.Context, domain.Callback, string) (int, error)
}

type Plugins struct {
	Drafts     provider.TriggerValidationStore
	Store      Subscriptions
	Client     TriggerClient
	Vault      provider.Vault
	TriggerURL string
	Debug      PluginListener
}

type runtime struct {
	provider provider.TriggerProvider
	request  provider.TriggerRequest
}

func providerError(err error, loading bool) error {
	var e *provider.PluginError
	if errors.As(err, &e) {
		if e.Kind == "PluginNotFoundError" || e.Kind == "PluginNotInstalledError" {
			return domain.ErrProvider
		}
		if !loading && e.Code > 0 {
			return domain.ErrPluginResponse
		}
	}
	if loading {
		return domain.ErrSubscription
	}
	if errors.Is(err, provider.ErrInvalid) || errors.Is(err, provider.ErrProtocol) {
		return domain.ErrPluginResponse
	}
	return err
}

// The provider and every sensitive field come from the stored subscription.
// In particular an event, node or HTTP caller cannot select the decryptor.
func (s Plugins) load(ctx context.Context, sub domain.Subscription, expected string) (runtime, error) {
	var rt runtime
	id, err := provider.ParseID(sub.Provider)
	if err != nil || s.Client == nil || s.Vault == nil {
		return rt, domain.ErrSubscription
	}
	p, err := s.Client.TriggerProvider(ctx, sub.Tenant, id)
	if err != nil {
		return rt, providerError(err, true)
	}
	if p.ID != id || p.Identifier == "" || expected != "" && p.Identifier != expected {
		return rt, domain.ErrSubscription
	}
	read := func(raw, kind string) (provider.Credentials, error) {
		if !strings.HasPrefix(raw, "{") {
			return nil, domain.ErrSubscription
		}
		fields, err := p.Fields(kind)
		if err != nil {
			return nil, err
		}
		return s.Vault.Decrypt(ctx, sub.Tenant, raw, provider.Secrets(fields))
	}
	creds, err := read(sub.Credentials, sub.CredentialType)
	if err != nil {
		return rt, domain.ErrSubscription
	}
	properties, err := read(sub.Properties, "properties")
	if err != nil {
		return rt, domain.ErrSubscription
	}
	rt.provider = p
	rt.request = provider.TriggerRequest{
		Dispatch: provider.Dispatch{Tenant: sub.Tenant, ID: id, Identifier: p.Identifier, CredentialType: sub.CredentialType, Credentials: creds},
		Subscription: provider.Object{"endpoint": strings.TrimRight(s.TriggerURL, "/") + "/triggers/plugin/" + url.PathEscape(sub.Endpoint),
			"expires_at": sub.Expires, "parameters": sub.Parameters, "properties": properties},
	}
	return rt, nil
}

func (s Plugins) Dispatch(ctx context.Context, sub domain.Subscription, raw []byte) (domain.Callback, []byte, error) {
	var c domain.Callback
	rt, err := s.load(ctx, sub, "")
	if err != nil {
		return c, nil, err
	}
	rt.request.RawHTTP = raw
	result, err := s.Client.Trigger(ctx, rt.request)
	if err != nil {
		return c, nil, providerError(err, false)
	}
	wire, _ := result["response"].(string)
	reply, err := hex.DecodeString(wire)
	events, ok := result["events"].([]any)
	user, hasUser := result["user_id"].(string)
	if err != nil || len(reply) == 0 || !ok || !hasUser {
		return c, nil, domain.ErrPluginResponse
	}
	if _, err := identity.SessionID(user, false); err != nil {
		return c, nil, domain.ErrPluginResponse
	}
	payload := domain.Fields{}
	if v, exists := result["payload"]; exists {
		payload, ok = v.(domain.Fields)
		if !ok {
			return c, nil, domain.ErrPluginResponse
		}
	}
	c = domain.Callback{ID: uuid.NewString(), Tenant: sub.Tenant, Subscription: sub.ID, Endpoint: sub.Endpoint, Provider: sub.Provider, Identifier: rt.provider.Identifier, Session: user, Raw: raw, Payload: payload}
	for _, v := range events {
		name, ok := v.(string)
		if !ok {
			return c, nil, domain.ErrPluginResponse
		}
		if _, ok := rt.provider.Event(name); !ok {
			return c, nil, domain.ErrEvent
		}
		c.Events = append(c.Events, name)
	}
	return c, reply, nil
}

func (s Plugins) Accept(ctx context.Context, c domain.Callback) error {
	if len(c.Events) == 0 {
		return nil
	}
	if err := s.Store.Accept(ctx, c); err != nil {
		return err
	}
	if s.Debug != nil {
		for _, name := range c.Events {
			// A listener failure cannot roll back an accepted production event.
			_, _ = s.Debug.NotifyPlugin(ctx, c, name)
		}
	}
	return nil
}

// ValidateDraft relays only the challenge response. Events on a temporary
// endpoint are never admitted to the delivery queue or a debug session.
func (s Plugins) ValidateDraft(ctx context.Context, target provider.TriggerValidation, raw []byte) ([]byte, error) {
	id, err := provider.ParseID(target.Provider)
	if err != nil || id.String() != target.Provider {
		return nil, domain.ErrProvider
	}
	p, err := s.Client.TriggerProvider(ctx, target.Tenant, id)
	if err != nil || p.ID != id || p.Identifier == "" || p.ID.Check(p.Identifier) != nil {
		return nil, domain.ErrProvider
	}
	result, err := s.Client.Trigger(ctx, provider.TriggerRequest{
		Dispatch:     provider.Dispatch{Tenant: target.Tenant, ID: id, Identifier: p.Identifier, CredentialType: "unauthorized", Credentials: provider.Credentials{}},
		Subscription: provider.Object{"endpoint": target.Endpoint, "parameters": provider.Object{}, "properties": target.Properties, "expires_at": target.Expires}, RawHTTP: raw})
	if err != nil {
		return nil, err
	}
	wire, _ := result["response"].(string)
	return hex.DecodeString(wire)
}
