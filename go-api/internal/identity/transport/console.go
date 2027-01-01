package transport

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type Console struct{ Auth *usecase.Console }

const prefix = "/console/api/"
const bodyLimit = 1 << 20

func (c Console) Register(mux *http.ServeMux) {
	if c.Auth.Engines != nil {
		mux.HandleFunc("GET /internal/engine-route", c.engineRoute)
		mux.HandleFunc("GET "+prefix+"workspaces/current/engine-preference", c.Required(c.workspaceEngine))
		mux.HandleFunc("PUT "+prefix+"workspaces/current/engine-preference", c.Required(c.workspaceEngine))
	}
	mux.HandleFunc("GET "+serverMetadata, c.discoverMCP)
	mux.HandleFunc("GET "+resourceMetadata, c.discoverMCP)
	mux.HandleFunc("GET "+resourceMetadata+"/{resource_path...}", c.discoverMCP)
	c.registerMCPOAuth(mux)
	mux.HandleFunc("GET "+prefix+"mcp/authorize", c.Required(c.mcpConsent))
	mux.HandleFunc("POST "+prefix+"mcp/authorize", c.browserApproval(c.mcpConsent))
	c.registerProvider(mux)
	c.registerWeb(mux)
	c.registerPersonal(mux)
	c.registerKnowledgeConnections(mux)
	mux.HandleFunc("GET "+mcpAccountPath, c.personal(c.mcpServer))
	mux.HandleFunc("GET "+mcpAccountPath+"/connections", c.personal(c.mcpConnections))
	mux.HandleFunc("DELETE "+mcpAccountPath+"/connections/{grant_id}", c.personal(c.mcpConnections))
	c.registerPasswordFlows(mux)
	c.registerInner(mux)
	mux.HandleFunc("GET "+prefix+"oauth/login/{provider}", c.socialRequired(c.startSocial))
	mux.HandleFunc("GET "+prefix+"oauth/authorize/{provider}", c.socialRequired(c.authorizeSocial))
	mux.HandleFunc("POST "+prefix+"account/delete/feedback", c.deletionFeedback)
	mux.HandleFunc("POST "+prefix+"email-code-login", c.codeLoginRequired(c.sendLoginCode))
	mux.HandleFunc("POST "+prefix+"email-code-login/validity", c.codeLoginRequired(c.verifyLoginCode))
	mux.HandleFunc("GET "+prefix+"all-workspaces", c.allWorkspaces)
	mux.HandleFunc("POST "+prefix+"workspaces/activate", c.activateWorkspace)
	c.registerResourceAccess(mux)
	mux.HandleFunc("GET /v1/{$}", func(w http.ResponseWriter, r *http.Request) {
		httpserver.WriteJSON(w, 200, map[string]string{"welcome": "Dify OpenAPI", "api_version": "v1", "server_version": domain.InstalledVersion})
	})
	mux.HandleFunc("GET "+prefix+"ping", func(w http.ResponseWriter, _ *http.Request) {
		httpserver.WriteJSON(w, 200, map[string]string{"result": "pong"})
	})
	mux.HandleFunc("GET "+prefix+"version", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if !q.Has("current_version") {
			// This endpoint used FastOpenAPI's parameter error envelope.
			const message = "Validation error for parameter 'query'"
			httpserver.WriteJSON(w, 422, map[string]any{"error": map[string]any{"details": message, "message": message, "status": 422, "type": "validation_error"}})
			return
		}
		httpserver.WriteJSON(w, 200, c.Auth.CheckVersion(r.Context(), q.Get("current_version")))
	})
	mux.HandleFunc("GET "+prefix+"init", c.initStatus)
	mux.HandleFunc("POST "+prefix+"init", c.validateInit)
	mux.HandleFunc("GET "+prefix+"setup", c.setupStatus)
	mux.HandleFunc("POST "+prefix+"setup", c.install)
	mux.HandleFunc("POST "+prefix+"login", c.login)
	mux.HandleFunc("GET "+prefix+"activate/check", c.checkInvitation)
	mux.HandleFunc("POST "+prefix+"activate", c.activate)
	mux.HandleFunc("POST "+prefix+"logout", c.logout)
	mux.HandleFunc("POST "+prefix+"refresh-token", c.refresh)
	mux.HandleFunc("GET "+prefix+"explore/banners", c.banners)
	mux.HandleFunc("GET "+prefix+"system-features", c.systemFeatures)
	for pattern, handler := range map[string]http.HandlerFunc{
		"POST /console/api/workspaces/{workspace}/members/pending-invitations/revoke":           c.revokePending,
		"GET /console/api/workspaces/{workspace}/members/pending-invitations":                   c.pendingInvitations,
		"POST /console/api/workspaces/current/members/send-owner-transfer-confirm-email":        c.sendOwnerCode,
		"POST /console/api/workspaces/current/members/owner-transfer-check":                     c.checkOwnerCode,
		"POST /console/api/workspaces/current/members/{member_id}/owner-transfer":               c.transferOwner,
		"POST /console/api/workspaces/current/members/invite-email":                             c.inviteMembers,
		"GET /console/api/workspaces/current/dataset-operators":                                 c.datasetOperators,
		"DELETE /console/api/workspaces/current/members/{member_id}":                            c.removeMember,
		"PUT /console/api/workspaces/current/members/{member_id}/update-role":                   c.setMemberRole,
		"GET /console/api/workspaces/current/members":                                           c.members,
		"GET /console/api/resource-access-tokens":                                               c.resourceTokens,
		"POST /console/api/resource-access-tokens":                                              c.resourceTokens,
		"PATCH /console/api/resource-access-tokens/{tokenID}":                                   c.resourceTokens,
		"DELETE /console/api/resource-access-tokens/{tokenID}/relations/{relationID}":           c.resourceTokens,
		"GET /console/api/account/integrates":                                                   c.accountIntegrations,
		"GET /console/api/apps/{app_id}/network-access-group":                                   c.cloudOnly(c.appNetwork),
		"PUT /console/api/apps/{app_id}/network-access-group":                                   c.cloudOnly(c.appNetwork),
		"GET /console/api/apps/{app_id}/network-access-group/status":                            c.cloudOnly(c.appNetwork),
		"GET /console/api/workspaces/current/network-access-groups":                             c.cloudOnly(c.networkGroups),
		"POST /console/api/workspaces/current/network-access-groups":                            c.cloudOnly(c.networkGroups),
		"GET /console/api/workspaces/current/network-access-groups/{group_id}":                  c.cloudOnly(c.networkGroups),
		"PUT /console/api/workspaces/current/network-access-groups/{group_id}":                  c.cloudOnly(c.networkGroups),
		"DELETE /console/api/workspaces/current/network-access-groups/{group_id}":               c.cloudOnly(c.networkGroups),
		"GET /console/api/workspaces/current/network-access-groups/current-ip":                  c.cloudOnly(c.networkIP),
		"GET /console/api/workspaces/current/network-access-groups/{group_id}/check-current-ip": c.cloudOnly(c.networkIP),
		"GET /console/api/billing/subscription":                                                 c.cloudOnly(c.billingPortal),
		"GET /console/api/billing/invoices":                                                     c.cloudOnly(c.billingPortal),
		"GET /console/api/compliance/download":                                                  c.cloudOnly(c.complianceReport),
		"GET /console/api/notification":                                                         c.cloudOnly(c.notifications),
		"POST /console/api/notification/dismiss":                                                c.cloudOnly(c.notifications),
		"GET /console/api/account/education":                                                    c.cloudOnly(c.education),
		"POST /console/api/account/education":                                                   c.cloudOnly(c.education),
		"GET /console/api/account/education/verify":                                             c.cloudOnly(c.education),
		"GET /console/api/account/education/autocomplete":                                       c.cloudOnly(c.education),
		"POST /console/api/account/delete":                                                      c.requestDeletion,
		"GET /console/api/account/delete/verify":                                                c.sendDeletionCode,
		"POST /console/api/account/change-email":                                                c.changeEmail,
		"POST /console/api/account/change-email/validity":                                       c.changeEmail,
		"POST /console/api/account/change-email/reset":                                          c.changeEmail,
		"POST /console/api/account/change-email/check-email-unique":                             c.checkEmailAvailable,
		"GET /console/api/account/avatar":                                                       c.avatarURL,
		"GET /console/api/account/profile":                                                      c.profile,
		"PATCH /console/api/account/profile":                                                    c.patchProfile,
		"POST /console/api/account/password":                                                    c.changePassword,
		"POST /console/api/account/init":                                                        c.initializeAccount,
		"GET /console/api/workspaces/current/permission":                                        c.workspacePermission,
		"GET /console/api/workspaces/custom-config":                                             c.workspaceConfig,
		"POST /console/api/workspaces/custom-config":                                            c.workspaceConfig,
		"POST /console/api/workspaces/info":                                                     c.workspaceInfo,
		"GET /console/api/workspaces":                                                           c.workspaces,
		"GET /console/api/workspaces/current/summary":                                           c.summary,
		"POST /console/api/workspaces/switch":                                                   c.switchWorkspace,
		"GET /console/api/workspaces/current/rbac/roles":                                        c.roles,
		"GET /console/api/workspaces/current/rbac/members/{member_id}/rbac-roles":               c.memberRoles,
		"PUT /console/api/workspaces/current/rbac/members/{member_id}/rbac-roles":               c.replaceMemberRoles,
		"GET /console/api/workspaces/current/rbac/roles/{role_id}":                              c.roleItem,
		"PUT /console/api/workspaces/current/rbac/roles/{role_id}":                              c.roleItem,
		"DELETE /console/api/workspaces/current/rbac/roles/{role_id}":                           c.roleItem,
		"POST /console/api/workspaces/current/rbac/roles":                                       c.roleItem,
		"POST /console/api/workspaces/current/rbac/roles/{role_id}/copy":                        c.roleItem,
		"GET /console/api/workspaces/current/rbac/roles/{role_id}/members":                      c.roleMembers,
		"GET /console/api/workspaces/current/rbac/role-permissions/catalog":                     c.permissionCatalog(""),
		"GET /console/api/workspaces/current/rbac/role-permissions/catalog/app":                 c.permissionCatalog("app"),
		"GET /console/api/workspaces/current/rbac/role-permissions/catalog/dataset":             c.permissionCatalog("dataset"),
		"GET /console/api/workspaces/current/rbac/role-permissions/catalog/agent":               c.permissionCatalog("agent"),
		"GET /console/api/workspaces/current/rbac/access-policies":                              c.policies,
		"POST /console/api/workspaces/current/rbac/access-policies":                             c.policies,
		"GET /console/api/workspaces/current/rbac/access-policies/{policy_id}":                  c.policies,
		"DELETE /console/api/workspaces/current/rbac/access-policies/{policy_id}":               c.policies,
		"PUT /console/api/workspaces/current/rbac/access-policies/{policy_id}":                  c.policies,
		"POST /console/api/workspaces/current/rbac/access-policies/{policy_id}/copy":            c.policies,
		"PUT /console/api/workspaces/current/rbac/access-policy-bindings/{binding_id}/lock":     c.bindingLock(true),
		"PUT /console/api/workspaces/current/rbac/access-policy-bindings/{binding_id}/unlock":   c.bindingLock(false),
		"GET /console/api/workspaces/current/rbac/my-permissions":                               c.permissions,
		"GET /console/api/onboarding/step-by-step-tour/state":                                   c.tour,
		"PATCH /console/api/onboarding/step-by-step-tour/state":                                 c.tour,
		"GET /console/api/system-features/license":                                              c.licenseDetail,
		"GET /console/api/code-based-extension":                                                 c.codeExtensions,
		"GET /console/api/features":                                                             c.features,
		"GET /console/api/features/vector-space":                                                c.vectorSpace,
	} {
		mux.HandleFunc(pattern, c.Required(handler))
	}
}

func (c Console) cloudOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c.Auth.Config.Edition != "CLOUD" {
			WriteError(w, domain.Reject(404, "not_found", "Not Found"))
			return
		}
		next(w, r)
	}
}

func (c Console) cookie(r *http.Request, name string) string {
	cookie, err := r.Cookie(c.Auth.Config.CookieName(name))
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (c Console) setCookie(w http.ResponseWriter, name, value string, ttl time.Duration) {
	cfg := c.Auth.Config
	cookie := &http.Cookie{Name: cfg.CookieName(name), Value: value, Domain: cfg.CookieDomain, Path: "/",
		Secure: cfg.SecureCookies(), HttpOnly: name != "csrf_token", SameSite: http.SameSiteLaxMode}
	if value == "" {
		cookie.Expires = time.Unix(0, 0).UTC()
	} else {
		cookie.MaxAge = int(ttl.Seconds())
		cookie.Expires = time.Now().Add(ttl)
	}
	http.SetCookie(w, cookie)
}

func (c Console) tokens(w http.ResponseWriter, t usecase.Tokens) {
	w.Header().Set("Cache-Control", "no-store")
	c.setCookie(w, "csrf_token", t.CSRF, c.Auth.Config.AccessTTL)
	c.setCookie(w, "access_token", t.Access, c.Auth.Config.AccessTTL)
	c.setCookie(w, "refresh_token", t.Refresh, c.Auth.Config.RefreshTTL)
}

var archiveDownloadFile = regexp.MustCompile(`^/console/api/workflow-run-archives/downloads/[a-f0-9]+/file$`)

var beaconDraft = regexp.MustCompile(`^/console/api/apps/[a-f0-9-]+/workflows/draft$`)

func (c Console) accessToken(r *http.Request) string {
	if cookie := c.cookie(r, "access_token"); cookie != "" {
		return cookie
	}
	return domain.Bearer(r.Header.Get("Authorization"))
}

func (c Console) Required(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := c.accessToken(r)
		// Native browser navigation to the signed download cannot add a CSRF header.
		exempt := beaconDraft.MatchString(r.URL.Path) || r.Method == http.MethodGet && archiveDownloadFile.MatchString(r.URL.Path)
		sub, err := c.Auth.Authenticate(r.Context(), token, r.Header.Get("X-CSRF-Token"), c.cookie(r, "csrf_token"), !exempt)
		if err != nil {
			WriteError(w, err)
			return
		}
		if sub.Uninitialized && r.URL.Path != prefix+"account/init" {
			httpserver.WriteError(w, 400, "account_not_initialized", "The account has not been initialized yet. Please proceed with the initialization process first.")
			return
		}
		next(w, r.WithContext(domain.WithConsole(r.Context(), sub)))
	}
}

func validEmail(email string) bool {
	address, err := mail.ParseAddress(email)
	return err == nil && address.Address == email && len(email) <= 255 && strings.Contains(email, "@")
}

func invalid(w http.ResponseWriter, message string) {
	httpserver.WriteError(w, 422, "unprocessable_entity", message)
}

func (c Console) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email, Password *string
		Mode            string
		InviteToken     *string `json:"invite_token"`
	}
	in.Mode = "console"
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return
	}
	var missing []string
	if in.Email == nil {
		missing = append(missing, "email")
	}
	if in.Password == nil {
		missing = append(missing, "password")
	}
	if len(missing) > 0 {
		httpserver.MissingFields(w, missing...)
		return
	}
	if !validEmail(*in.Email) || in.Mode != "console" && in.Mode != "end_user" {
		invalid(w, "Invalid email or login mode.")
		return
	}
	if !c.loginMode(w, in.Mode, in.InviteToken) {
		return
	}
	var invite string
	if in.InviteToken != nil {
		if *in.InviteToken == "" {
			WriteError(w, domain.ErrInvite)
			return
		}
		invite = *in.InviteToken
	}
	password, err := base64.StdEncoding.DecodeString(*in.Password)
	if err != nil || !utf8.Valid(password) {
		httpserver.WriteError(w, 401, "authentication_failed", "Invalid encrypted data")
		return
	}
	if invite != "" && !domain.ValidPassword(string(password)) {
		httpserver.WriteError(w, 400, "invalid_account_password", "Password must contain letters and numbers, and the length must be at least 8 characters.")
		return
	}
	tokens, err := c.Auth.Login(r.Context(), *in.Email, string(password), httpserver.RemoteIP(r), invite, in.Mode == "end_user")
	if errors.Is(err, domain.ErrNoWorkspace) {
		httpserver.WriteJSON(w, 200, map[string]any{"result": "fail", "data": err.Error()})
		return
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	c.tokens(w, tokens)
	httpserver.WriteJSON(w, 200, map[string]any{"result": "success", "data": nil})
}

func (c Console) logout(w http.ResponseWriter, r *http.Request) {
	err := c.Auth.Sessions.Revoke(r.Context(), c.cookie(r, "refresh_token"))
	c.clearAuthCookies(w)
	c.setCookie(w, "webapp_access_token", "", 0)
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]string{"result": "success"})
}

func (c Console) refresh(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"`
	}
	in.Mode = "console"
	if r.ContentLength != 0 && !decodeConsoleForm(w, r, &in) {
		return
	}
	if in.Mode != "console" && in.Mode != "end_user" {
		invalid(w, "Invalid login mode.")
		return
	}
	if !c.loginMode(w, in.Mode, nil) {
		return
	}
	old := c.cookie(r, "refresh_token")
	if old == "" {
		httpserver.WriteJSON(w, 401, map[string]string{"result": "fail", "message": "No refresh token provided"})
		return
	}
	tokens, err := c.Auth.Refresh(r.Context(), old, in.Mode == "end_user")
	if err != nil {
		if errors.Is(err, domain.ErrRefresh) || errors.Is(err, domain.ErrBanned) || errors.Is(err, domain.ErrRefreshAccount) {
			httpserver.WriteJSON(w, 401, map[string]string{"result": "fail", "message": err.Error()})
		} else {
			WriteError(w, err)
		}
		return
	}
	c.tokens(w, tokens)
	httpserver.WriteJSON(w, 200, map[string]string{"result": "success"})
}

func (c Console) Admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if err := c.Auth.CheckAdminKey(c.accessToken(r)); err != nil {
			WriteError(w, err)
			return
		}
		next(w, r)
	}
}
