package usecase

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type personalClient struct {
	ref     connection.ClientRef
	id      provider.ID
	params  provider.Credentials
	trusted bool
}

func (c personalClient) dispatch(g connection.Guest, values provider.Credentials) provider.Dispatch {
	return provider.Dispatch{Tenant: g.Tenant, User: g.User, ID: c.id, Identifier: c.ref.Artifact, Credentials: values, CredentialType: "oauth2"}
}

// Revocation uses the original client and manifest even when disabled.
// New grants, checks and refreshes require a currently enabled client.
func (s *Service) personalClient(ctx context.Context, tenant, name, source string, pin *connection.ClientRef) (personalClient, error) {
	var out personalClient
	id, err := provider.ToolID(name)
	if err != nil || id.String() != name {
		return out, connection.ErrConfiguration
	}
	snapshot, err := s.Personal.Store.ReadOAuthClient(ctx, provider.Scope{Tenant: tenant}, provider.OAuthProvider{ID: id})
	if err != nil {
		return out, err
	}
	var sealed, configuration string
	switch source {
	case "platform":
		sealed, configuration = snapshot.System, snapshot.SystemID
	case "workspace":
		if pin == nil && !snapshot.Enabled {
			return out, connection.ErrReconnect
		}
		sealed, configuration = snapshot.Sealed, snapshot.ID
	default:
		return out, connection.ErrReconnect
	}
	if configuration == "" || sealed == "" {
		return out, connection.ErrReconnect
	}
	fingerprint := *connection.NewClient(source, configuration, sealed).Fingerprint
	var tool provider.ToolProvider
	if pin != nil {
		if pin.Artifact == "" || pin.Source != source || id.Check(pin.Artifact) != nil || configuration != pin.Configuration || fingerprint != pin.Fingerprint {
			return out, connection.ErrReconnect
		}
		manifest, err := s.Personal.Daemon.Manifest(ctx, tenant, pin.Artifact)
		if err != nil {
			return out, connection.ErrCheckUnavailable
		}
		data, _ := manifest["tool"].(provider.Object)
		meta, _ := data["identity"].(provider.Object)
		if data["oauth_schema"] == nil || meta["name"] != id.Name && meta["name"] != name {
			return out, connection.ErrConfiguration
		}
		tool = provider.ToolProvider{ID: id, Identifier: pin.Artifact, Declaration: data}
	} else {
		tool, err = s.currentProvider(ctx, tenant, &connection.Provider{Name: name})
		if err != nil {
			return out, err
		}
		out.trusted = s.trustedPlugin(ctx, tenant, tool.Identifier)
		if len(tool.Schema("oauth2")) == 0 || source == "platform" && !out.trusted || source == "workspace" && len(tool.Schema("client")) == 0 {
			return out, connection.ErrConfiguration
		}
	}
	if source == "platform" {
		out.params, err = crypto.DecryptSystemParams(s.Auth.Config.SecretKey, sealed)
	} else {
		fields, e := tool.Fields("client")
		if e != nil || !json.Valid([]byte(sealed)) {
			return out, connection.ErrSecret
		}
		out.params, err = s.Personal.Vault.Decrypt(ctx, tenant, sealed, provider.Secrets(fields))
	}
	if err != nil {
		return personalClient{}, connection.ErrSecret
	}
	if len(out.params) == 0 {
		return personalClient{}, connection.ErrConfiguration
	}
	out.id = id
	out.ref = connection.ClientRef{Source: source, Configuration: configuration, Fingerprint: fingerprint, Artifact: tool.Identifier}
	if value, ok := out.params["client_id"].(string); ok {
		out.ref.ClientID = &value
	}
	if pin != nil && !pin.SameCredentials(out.ref) {
		return personalClient{}, connection.ErrReconnect
	}
	return out, nil
}

func (s *Service) DeletePersonalConnection(ctx context.Context, g connection.Guest, id string) error {
	row, err := s.Apps.PersonalConnection(ctx, g, id)
	if err != nil {
		return err
	}
	if err = s.Apps.DeletePersonalConnection(ctx, g, row.Guard()); err != nil {
		return err
	}
	if row.Info.Kind == "oauth2" {
		s.revokeDeleted(ctx, g, row)
	}
	return nil
}

func (s *Service) revokeDeleted(ctx context.Context, g connection.Guest, row connection.Record) {
	if row.Fingerprint == "" || row.Artifact == "" || row.Sealed == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	client, err := s.personalClient(ctx, g.Tenant, row.Info.Provider, row.Source, &row.ClientRef)
	if err == nil {
		if values, e := s.openConnection(ctx, g.Tenant, row.Sealed); e == nil {
			status, e := s.Personal.Daemon.RevokeOAuth(ctx, client.dispatch(g, values), client.params)
			if e == nil && (status.Status == "revoked" || status.Status == "unsupported") {
				return
			}
		}
	}
	slog.WarnContext(ctx, "OAuth revocation incomplete after deleting personal connection", "connection_id", row.Info.ID)
}
