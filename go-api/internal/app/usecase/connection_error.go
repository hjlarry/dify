package usecase

import (
	"errors"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// ConnectionFailure is the common Web contract for connection management,
// preflight and admission through either Workflow or Chatflow.
func ConnectionFailure(err error) (*identity.Rejection, map[string]any) {
	switch {
	case errors.Is(err, connection.ErrRevisionChanged):
		var revision any
		var change *connection.RevisionChange
		if errors.As(err, &change) && change.Current != "" {
			revision = change.Current
		}
		return identity.Reject(409, "connection_revision_changed", "The connection requirements changed. Refresh and confirm again."), map[string]any{"connection_revision": revision}
	case errors.Is(err, connection.ErrRequired):
		return identity.Reject(400, "connection_required", "Select a connection for every required tool before running."), nil
	case errors.Is(err, connection.ErrPayload):
		return identity.Reject(400, "invalid_param", "Invalid connection execution payload."), nil
	case errors.Is(err, connection.ErrCheckUnavailable):
		return identity.Reject(503, "credential_check_unavailable", "Credential validation is temporarily unavailable."), nil
	case errors.Is(err, connection.ErrOAuth):
		return identity.Reject(400, "connection_oauth_failed", "OAuth authorization could not be completed. Start authorization again."), nil
	case errors.Is(err, connection.ErrReconnect):
		return identity.Reject(409, "connection_reauthorization_required", "The OAuth client changed or is unavailable. Start authorization again."), nil
	case errors.Is(err, connection.ErrCredentials):
		return identity.Reject(400, "connection_credentials_invalid", "Invalid credentials for this provider."), nil
	case errors.Is(err, connection.ErrConflict):
		return identity.Reject(409, "connection_conflict", "Connection changed during the operation."), nil
	case errors.Is(err, connection.ErrSecret):
		return identity.Reject(503, "connection_credentials_unavailable", "Connection credentials are temporarily unavailable."), nil
	case errors.Is(err, connection.ErrConversation):
		return identity.Reject(404, "not_found", "Conversation Not Exists."), nil
	case errors.Is(err, connection.ErrNotFound):
		return identity.Reject(404, "connection_not_found", "Connection not found."), nil
	case errors.Is(err, connection.ErrLogin):
		return identity.Reject(401, "end_user_login_required", "Sign in to use personal connections."), nil
	case errors.Is(err, connection.ErrIdentity):
		return identity.Reject(401, "unauthorized", "Invalid connection identity."), nil
	case errors.Is(err, connection.ErrConfiguration):
		return identity.Reject(400, "connection_configuration_invalid", "The connection is not compatible with this tool configuration."), nil
	}
	return nil, nil
}
