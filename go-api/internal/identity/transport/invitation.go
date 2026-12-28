package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) inviteActor(r *http.Request) (string, error) {
	access := c.cookie(r, "access_token")
	if access == "" {
		access = domain.Bearer(r.Header.Get("Authorization"))
	}
	return c.Auth.InviteAccount(access, c.cookie(r, "csrf_token"), r.Header.Get("X-CSRF-Token"))
}
func (c Console) checkInvitation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	if !q.Has("token") {
		httpserver.MissingFields(w, "token")
		return
	}
	actor, _ := c.inviteActor(r)
	i, err := c.Auth.Invitation(r.Context(), domain.InviteLookup{Token: q.Get("token"), Email: q.Get("email"), WorkspaceID: q.Get("workspace_id")})
	if errors.Is(err, domain.ErrInvite) {
		httpserver.WriteJSON(w, 200, map[string]bool{"is_valid": false})
		return
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"is_valid": true, "data": map[string]any{
		"workspace_name": i.WorkspaceName, "workspace_id": i.WorkspaceID, "email": i.Email,
		"account_status": i.Status, "requires_setup": i.SetupRequired(), "is_current_account": actor == i.AccountID,
	}})
}
func (c Console) activate(w http.ResponseWriter, r *http.Request) {
	var in domain.Activation
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return
	}
	actor, err := c.inviteActor(r)
	if err != nil {
		WriteError(w, err)
		return
	}
	err = c.Auth.Activate(r.Context(), in, actor)
	if errors.Is(err, domain.ErrInvite) {
		err = domain.ErrAlreadyActivated
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]string{"result": "success"})
}
