package transport

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) members(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	values := r.URL.Query()
	q := domain.MemberQuery{Keyword: strings.TrimSpace(values.Get("keyword"))}
	switch lang := strings.ToLower(strings.TrimSpace(values.Get("language"))); lang {
	case "en", "ja", "zh":
		q.Language = lang
	}
	if values.Has("page") || values.Has("limit") || values.Has("keyword") {
		q.Page, q.Limit = 1, 50
		for key, v := range map[string]*int32{"page": &q.Page, "limit": &q.Limit} {
			if !values.Has(key) {
				continue
			}
			n, err := strconv.ParseInt(values.Get(key), 10, 32)
			if err != nil || n <= 0 || key == "limit" && n > 100 {
				WriteError(w, domain.Reject(400, "invalid_param", "Invalid "+key+"."))
				return
			}
			*v = int32(n)
		}
		if utf8.RuneCountInString(values.Get("keyword")) > 255 {
			WriteError(w, domain.Reject(400, "invalid_param", "Invalid keyword."))
			return
		}
	}
	members, err := c.Auth.Members(r.Context(), sc, q)
	respond(w, members, err)
}

func (c Console) pendingInvitations(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	pending, err := c.Auth.PendingInvitations(r.Context(), sc, r.PathValue("workspace"))
	respond(w, map[string]any{"invitations": pending}, err)
}

func (c Console) datasetOperators(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	members, err := c.Auth.Accounts.Members(r.Context(), sc.ID, strings.TrimRight(c.Auth.Config.ConsoleAPIURL, "/"), domain.MemberQuery{Operators: true})
	for i := range members.Accounts {
		members.Accounts[i].Roles = []commercial.MemberRole{}
	}
	respond(w, members, err)
}

// OpenAPI returns the legacy role of the membership. It does not need
// enterprise role enrichment, last activity or private avatar URLs.
func (o *OpenAPI) openMembers(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	page, ok := httpserver.ParseOpenPage(w, r, 20, true)
	if !ok {
		return
	}
	query := domain.MemberQuery{Page: int32(min(page.Page, math.MaxInt32)), Limit: int32(page.Limit)}
	members, err := o.Auth.Accounts.Members(r.Context(), caller.Workspace.ID, "", query)
	if err != nil {
		WriteError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(members.Accounts))
	for _, m := range members.Accounts {
		out = append(out, map[string]any{"id": m.ID, "name": m.Name, "email": m.Email, "status": m.Status, "avatar": m.Avatar, "role": m.Role})
	}
	page.Write(w, "get.workspace.member", map[string]any{"workspace_id": caller.Workspace.ID}, *members.Total, out)
}

func memberRole(w http.ResponseWriter, r *http.Request, open bool) (string, bool) {
	b, ok := httpserver.ReadOpenBody(w, r, "MemberRoleUpdatePayload", bodyLimit)
	if !ok {
		return "", false
	}
	role := b.String("role", true, 0)
	if open && role != nil && *role != "normal" && *role != "admin" {
		b.Reject("role", "literal_error", "Input should be 'normal' or 'admin'")
	}
	if open && !b.Valid(w) || !open && !b.ValidFields(w) {
		return "", false
	}
	return *role, true
}

func (c Console) setMemberRole(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	role, ok := memberRole(w, r, false)
	if !ok {
		return
	}
	err := c.Auth.ChangeMemberRole(r.Context(), sc, r.PathValue("member_id"), role)
	respond(w, map[string]string{"result": "success"}, err)
}

func openMemberError(err error) error {
	if errors.Is(err, domain.ErrMemberMissing) {
		return domain.Reject(404, "not_found", "member not found")
	}
	if errors.Is(err, domain.ErrMemberSelf) || errors.Is(err, domain.ErrMemberRoleAssigned) || errors.Is(err, domain.ErrMemberDenied) || errors.Is(err, domain.ErrMemberRemoveDenied) || errors.Is(err, domain.ErrMemberInvalidRole) {
		return domain.Reject(400, "bad_request", err.Error())
	}
	return err
}

func (o *OpenAPI) openSetMemberRole(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	sc := domain.ConsoleSubject{AccountID: caller.Account, Workspace: *caller.Workspace}
	if err := o.Auth.CheckMemberManager(r.Context(), sc, "workspace_role_manage"); err != nil {
		WriteError(w, err)
		return
	}
	role, ok := memberRole(w, r, true)
	if !ok {
		return
	}
	err := o.Auth.ChangeMemberRole(r.Context(), sc, r.PathValue("member_id"), role)
	respond(w, map[string]string{"result": "success"}, openMemberError(err))
}

func (c Console) removeMember(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	query := httpserver.OpenQuery(r)
	query.BoolDefault("keep_as_platform_contact", false)
	if !query.ValidFields(w) {
		return
	}
	err := c.Auth.RemoveMember(r.Context(), sc, r.PathValue("member_id"))
	respond(w, map[string]string{"result": "success", "tenant_id": sc.ID}, err)
}

func (o *OpenAPI) openRemoveMember(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	sc := domain.ConsoleSubject{AccountID: caller.Account, Workspace: *caller.Workspace}
	if err := o.Auth.CheckMemberManager(r.Context(), sc, "workspace_member_manage"); err != nil {
		WriteError(w, err)
		return
	}
	err := o.Auth.RemoveMember(r.Context(), sc, r.PathValue("member_id"))
	respond(w, map[string]string{"result": "success"}, openMemberError(err))
}

func (c Console) revokePending(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	if r.PathValue("workspace") != sc.ID {
		WriteError(w, domain.Reject(403, "forbidden", "Access denied."))
		return
	}
	b, ok := httpserver.ReadOpenBody(w, r, "PendingInvitationRevokePayload", bodyLimit)
	if !ok {
		return
	}
	email := b.String("email", true, 255)
	if email != nil && !validEmail(*email) {
		b.Reject("email", "value_error", "value is not a valid email address")
	}
	if !b.ValidFields(w) {
		return
	}
	err := c.Auth.RevokePending(r.Context(), sc, sc.ID, *email)
	respond(w, map[string]string{"result": "success"}, err)
}
