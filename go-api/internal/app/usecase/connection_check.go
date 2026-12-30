package usecase

import (
	"context"
	"errors"
	"maps"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func checked(out provider.CredentialCheck) connection.Check {
	return connection.Check{CredentialCheck: out, At: time.Now().Unix()}
}
func checkFailure(status, reason string, retry bool) connection.Check {
	return checked(provider.CredentialCheck{Status: status, Reason: &reason, Retryable: retry})
}
func unavailableCheck() connection.Check {
	return checkFailure("temporarily_unavailable", "provider_unavailable", true)
}

func checkedState(previous string, check connection.Check) string {
	switch check.Status {
	case "valid":
		return "connected"
	case "invalid":
		return "invalid"
	}
	return previous
}

type checkSnapshot struct {
	revision int32
	check    connection.Check
}

// Re-read the owner and contract before opening any secret. After contacting
// the provider, fence the result against concurrent edits to the same row.
func (s *Service) checkConnection(ctx context.Context, g connection.Guest, id string, contract connection.Contract) (checkSnapshot, error) {
	var empty checkSnapshot
	row, err := s.Apps.PersonalConnection(ctx, g, id)
	if err != nil {
		return empty, err
	}
	target, err := s.requireProvider(ctx, contract, row.Info.Provider, row.Source)
	if err != nil {
		return empty, err
	}
	if row.Info.Kind == "oauth2" {
		result, err := s.checkOAuth(ctx, g, row, target.tool.Identifier)
		if err != nil {
			return empty, err
		}
		if _, err = s.requireProvider(ctx, contract, row.Info.Provider, row.Source); err != nil {
			return empty, err
		}
		return checkSnapshot{result.Revision, result.View.Check}, nil
	}
	if row.Info.Kind != "api-key" {
		return empty, connection.ErrConfiguration
	}
	values, err := s.openConnection(ctx, g.Tenant, row.Sealed)
	if err != nil {
		return empty, err
	}
	reply, err := s.checkPersonalKey(ctx, g, target.tool, values)
	if err != nil {
		return empty, err
	}
	result := checked(reply)
	if _, err = s.requireProvider(ctx, contract, row.Info.Provider, ""); err != nil {
		return empty, err
	}
	var change connection.Change
	if next := checkedState(row.Info.Status, result); next != row.Info.Status {
		change.State = next
	}
	current, err := s.Apps.UpdatePersonalConnection(ctx, g, row.Guard(), change)
	if err != nil {
		return empty, err
	}
	return checkSnapshot{current.Revision, result}, nil
}

func (s *Service) grantCredentials(ctx context.Context, g connection.Guest, row connection.Record, artifact string) (personalClient, provider.Credentials, error) {
	if row.Info.Status == "reconnect_required" || row.Source == "" || row.Artifact == "" {
		return personalClient{}, nil, connection.ErrReconnect
	}
	client, err := s.personalClient(ctx, g.Tenant, row.Info.Provider, row.Source, nil)
	if err != nil {
		return client, nil, err
	}
	if client.ref.Artifact != artifact {
		return client, nil, connection.ErrRevisionChanged
	}
	if !row.ClientRef.SameCredentials(client.ref) {
		return client, nil, connection.ErrReconnect
	}
	if row.Artifact != artifact && !client.trusted {
		return client, nil, connection.ErrRevisionChanged
	}
	values, err := s.openConnection(ctx, g.Tenant, row.Sealed)
	return client, values, err
}

func (s *Service) checkGrant(ctx context.Context, g connection.Guest, c personalClient, credentials provider.Credentials) connection.Check {
	result, err := s.Personal.Daemon.CheckTool(ctx, c.dispatch(g, credentials))
	if err != nil {
		return unavailableCheck()
	}
	return checked(result)
}

func expiredAt(exp *int64) bool { return exp != nil && *exp <= time.Now().Unix() }
func reportsExpired(r connection.Check) bool {
	return r.Status == "invalid" && r.Reason != nil && *r.Reason == "credential_expired"
}

func (s *Service) checkOAuth(ctx context.Context, g connection.Guest, row connection.Record, artifact string) (connection.RefreshResult, error) {
	var zero connection.RefreshResult
	force := !expiredAt(row.Info.Expires)
	if force {
		client, values, err := s.grantCredentials(ctx, g, row, artifact)
		if err != nil {
			return zero, err
		}
		check := s.checkGrant(ctx, g, client, values)
		if !reportsExpired(check) {
			return s.persistCheck(ctx, g, row, client, check, connection.Grant{})
		}
	}
	result, err := s.Apps.RefreshGuestGrant(ctx, g, row.Guard(), func(owned func() error) (connection.RefreshResult, error) {
		current, err := s.Apps.PersonalConnection(ctx, g, row.Info.ID)
		if err != nil {
			return zero, err
		}
		client, values, err := s.grantCredentials(ctx, g, current, artifact)
		if err != nil {
			return zero, err
		}
		if !expiredAt(current.Info.Expires) && (!force || current.Revision != row.Revision) {
			check := s.checkGrant(ctx, g, client, values)
			if !reportsExpired(check) {
				if err := owned(); err != nil {
					return zero, err
				}
				return s.persistCheck(ctx, g, current, client, check, connection.Grant{})
			}
		}
		if err := owned(); err != nil {
			return zero, err
		}
		check, grant, err := s.refreshAndCheck(ctx, g, client, values)
		if err != nil {
			return zero, err
		}
		if err := owned(); err != nil {
			return zero, err
		}
		return s.persistCheck(ctx, g, current, client, check, grant)
	})
	if err != nil {
		return zero, err
	}
	if result.View.ID != row.Info.ID {
		return zero, connection.ErrConflict
	}
	current, err := s.Apps.CheckGuestGrant(ctx, g, connection.OAuthCheck{
		Guard: connection.Guard{ID: result.View.ID, Revision: result.Revision}, Provider: row.Info.Provider, Client: result.Client, State: result.View.State})
	if err != nil {
		return zero, err
	}
	result.Revision = current.Revision
	result.View.State = current.Info.Status
	return result, nil
}

func (s *Service) refreshAndCheck(ctx context.Context, g connection.Guest, c personalClient, values provider.Credentials) (connection.Check, connection.Grant, error) {
	timeout, cancel := context.WithTimeout(ctx, 10*time.Second)
	grant, err := s.Personal.Daemon.RefreshOAuth(timeout, c.dispatch(g, values), s.Personal.OAuthRedirect(c.id.String(), false), c.params)
	cancel()
	expired := func() connection.Check { return checkFailure("invalid", "credential_expired", false) }
	if err != nil || len(grant.Credentials) == 0 {
		var plugin *provider.PluginError
		if errors.As(err, &plugin) && plugin.Kind == "NotImplementedError" {
			return expired(), connection.Grant{}, nil
		}
		return unavailableCheck(), connection.Grant{}, nil
	}
	// An OAuth server may rotate only the access token.
	maps.Copy(values, grant.Credentials)
	grant.Credentials = values
	sealed, err := s.encryptGrant(ctx, g.Tenant, grant)
	if err != nil {
		return connection.Check{}, connection.Grant{}, err
	}
	if expiredAt(sealed.Expires) {
		return expired(), sealed, nil
	}
	return s.checkGrant(ctx, g, c, values), sealed, nil
}

func (s *Service) persistCheck(ctx context.Context, g connection.Guest, row connection.Record, c personalClient, check connection.Check, grant connection.Grant) (connection.RefreshResult, error) {
	state := row.Info.Status
	if grant.Sealed != "" {
		state = "connected"
	}
	current, err := s.Apps.CheckGuestGrant(ctx, g, connection.OAuthCheck{Guard: row.Guard(), Provider: row.Info.Provider, Client: c.ref, State: checkedState(state, check), Refresh: grant})
	if err != nil {
		return connection.RefreshResult{}, err
	}
	return connection.RefreshResult{View: connection.CheckView{ID: current.Info.ID, State: current.Info.Status, Check: check}, Revision: current.Revision, Client: c.ref}, nil
}
