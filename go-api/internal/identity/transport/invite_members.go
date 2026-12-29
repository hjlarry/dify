package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) inviteMembers(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	b, ok := httpserver.ReadOpenBody(w, r, "MemberInvitePayload", bodyLimit)
	if !ok {
		return
	}
	raw, present := b.Take("emails", true)
	emails, valid := raw.([]any)
	var addresses []string
	if present && !valid {
		b.Reject("emails", "list_type", "Input should be a valid list")
	} else if valid && len(emails) == 0 {
		b.Reject("emails", "too_short", "List should have at least 1 item after validation, not 0")
	}
	for i, v := range emails {
		email, ok := v.(string)
		if !ok || !validEmail(email) {
			b.RejectAt([]any{"emails", i}, "value_error", "value is not a valid email address")
			continue
		}
		addresses = append(addresses, email)
	}
	role := b.String("role", true, 0)
	language := b.String("language", false, 0)
	if !b.ValidFields(w) {
		return
	}
	var lang string
	if language != nil {
		lang = *language
	}
	results, err := c.Auth.InviteMembers(r.Context(), sc, addresses, *role, lang, false)
	if err != nil {
		WriteError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, http.StatusCreated, map[string]any{"result": "success", "tenant_id": sc.ID, "invitation_results": results})
}

func openInvitationError(err error) error {
	switch {
	case errors.Is(err, domain.ErrMemberLimit):
		return domain.Reject(403, "member_limit_exceeded", "Subscription member limit reached.")
	case errors.Is(err, domain.ErrMemberLicense):
		return domain.Reject(403, "member_license_exceeded", "Workspace member license capacity reached.")
	case errors.Is(err, domain.ErrSeatLimit):
		return domain.Reject(400, "bad_request", "licensed seats limit exceeded")
	}
	return openMemberError(err)
}

func (o *OpenAPI) openInviteMember(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	sc := domain.ConsoleSubject{AccountID: caller.Account, Workspace: *caller.Workspace}
	if err := o.Auth.CheckMemberManager(r.Context(), sc, "workspace_member_manage"); err != nil {
		WriteError(w, err)
		return
	}
	if err := o.Auth.CheckInvitationQuota(r.Context(), sc.ID); err != nil {
		WriteError(w, openInvitationError(err))
		return
	}
	b, ok := httpserver.ReadOpenBody(w, r, "MemberInvitePayload", bodyLimit)
	if !ok {
		return
	}
	email := b.String("email", true, 255)
	if email != nil && !validEmail(*email) {
		b.Reject("email", "value_error", "value is not a valid email address")
	}
	role := b.String("role", true, 0)
	if role != nil && *role != "admin" && *role != "normal" {
		b.Reject("role", "literal_error", "Input should be 'normal' or 'admin'")
	}
	if !b.Valid(w) {
		return
	}
	results, err := o.Auth.InviteMembers(r.Context(), sc, []string{*email}, *role, "", true)
	if err != nil {
		WriteError(w, openInvitationError(err))
		return
	}
	if len(results) != 1 {
		WriteError(w, domain.ErrUnavailable)
		return
	}
	out := results[0]
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, 201, map[string]any{"result": "success", "email": out.Email, "tenant_id": sc.ID, "role": *role, "member_id": out.Account, "invite_url": out.URL})
}
