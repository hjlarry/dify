package transport

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const accessPrefix = "/console/api/workspaces/current/rbac/"

func (c Console) registerResourceAccess(mux *http.ServeMux) {
	for _, kind := range []string{"app", "dataset", "agent"} {
		workspace := accessPrefix + "workspace/" + kind + "s"
		resource := accessPrefix + kind + "s/{resource_id}"
		for _, path := range []string{workspace, resource} {
			mux.HandleFunc("GET "+path+"/access-policy", c.withAccessTarget(kind, c.accessMatrix))
			mux.HandleFunc("GET "+path+"/access-policies/{policy_id}/role-bindings", c.withAccessTarget(kind, c.policyRoles))
			mux.HandleFunc("GET "+path+"/access-policies/{policy_id}/member-bindings", c.withAccessTarget(kind, c.policyMembers))
		}
		mux.HandleFunc("GET "+resource+"/whitelist_config", c.withAccessTarget(kind, c.whitelistConfig))
		mux.HandleFunc("GET "+resource+"/whitelist", c.withAccessTarget(kind, c.resourceWhitelist))
		mux.HandleFunc("PUT "+resource+"/whitelist", c.withAccessTarget(kind, c.resourceWhitelist))
		mux.HandleFunc("GET "+resource+"/user-access-policies", c.withAccessTarget(kind, c.policyUsers))
		mux.HandleFunc("PUT "+resource+"/users/{target_account_id}/access-policies", c.withAccessTarget(kind, c.replaceUserPolicies))
		mux.HandleFunc("PUT "+workspace+"/access-policies/{policy_id}/bindings", c.withAccessTarget(kind, c.replaceBindings))
		mux.HandleFunc("DELETE "+resource+"/access-policies/{policy_id}/member-bindings", c.withAccessTarget(kind, c.deletePolicyMembers))
	}
}

type accessHandler func(http.ResponseWriter, *http.Request, commercial.AccessTarget)

func (c Console) withAccessTarget(kind string, handle accessHandler) http.HandlerFunc {
	return c.Required(func(w http.ResponseWriter, r *http.Request) {
		for _, key := range []string{"resource_id", "policy_id", "target_account_id"} {
			value := r.PathValue(key)
			// Member bindings on a single resource use a string path parameter.
			if value == "" || key == "policy_id" && r.PathValue("resource_id") != "" && strings.HasSuffix(r.Pattern, "/member-bindings") {
				continue
			}
			id, err := uuid.Parse(value)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			r.SetPathValue(key, id.String())
		}
		sc, _ := domain.Console(r.Context())
		if !c.Auth.Config.RBACEnabled {
			WriteError(w, commercial.ErrRBACUnavailable)
			return
		}
		if r.Method != http.MethodGet {
			if err := c.Auth.CheckPaidWorkspace(r.Context(), sc.ID); err != nil {
				WriteError(w, err)
				return
			}
		}
		handle(w, r, commercial.AccessTarget{Kind: kind, Resource: r.PathValue("resource_id"), Tenant: sc.ID, Actor: sc.AccountID, Language: rbacLanguage(r)})
	})
}

func (c Console) accessMatrix(w http.ResponseWriter, r *http.Request, t commercial.AccessTarget) {
	var q commercial.RoleQuery
	if t.Resource == "" {
		b := httpserver.OpenQuery(r)
		q = roleQuery(r, b)
		if !b.ValidFields(w) {
			return
		}
	}
	out, err := c.Auth.AccessMatrix(r.Context(), t, q)
	if t.Resource == "" {
		respond(w, out, err)
		return
	}
	respond(w, map[string]any{t.Kind + "_id": t.Resource, "items": out.Items}, err)
}
func (c Console) policyRoles(w http.ResponseWriter, r *http.Request, t commercial.AccessTarget) {
	out, err := c.Auth.Enterprise.PolicyRoles(r.Context(), t, r.PathValue("policy_id"))
	respond(w, out, err)
}
func (c Console) policyMembers(w http.ResponseWriter, r *http.Request, t commercial.AccessTarget) {
	out, err := c.Auth.Enterprise.PolicyMembers(r.Context(), t, r.PathValue("policy_id"))
	respond(w, out, err)
}
func (c Console) replaceBindings(w http.ResponseWriter, r *http.Request, t commercial.AccessTarget) {
	b, ok := httpserver.ReadOpenBody(w, r, "_ReplaceBindingsRequest", bodyLimit)
	if !ok {
		return
	}
	v := commercial.BindingReplacement{Roles: roleStrings(b, "role_ids", true), Accounts: roleStrings(b, "account_ids", true)}
	if !b.ValidFields(w) {
		return
	}
	out, err := c.Auth.Enterprise.ReplaceWorkspaceBindings(r.Context(), t, r.PathValue("policy_id"), v)
	respond(w, out, err)
}
func (c Console) deletePolicyMembers(w http.ResponseWriter, r *http.Request, t commercial.AccessTarget) {
	b, ok := httpserver.ReadOpenBody(w, r, "_DeleteMemberBindingsRequest", bodyLimit)
	if !ok {
		return
	}
	accounts := roleStrings(b, "account_ids", true)
	if !b.ValidFields(w) {
		return
	}
	err := c.Auth.Enterprise.RemoveResourceMembers(r.Context(), t, r.PathValue("policy_id"), accounts)
	respond(w, map[string]string{"result": "success"}, err)
}
func (c Console) bindingLock(locked bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(r.PathValue("binding_id"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		ctx := r.Context()
		sc, _ := domain.Console(ctx)
		if err = c.Auth.CheckRoleManagement(ctx, sc, true); err != nil {
			WriteError(w, err)
			return
		}
		out, err := c.Auth.Enterprise.SetBindingLock(ctx, sc.ID, sc.AccountID, id.String(), locked, rbacLanguage(r))
		respond(w, out, err)
	}
}

func (c Console) policyUsers(w http.ResponseWriter, r *http.Request, t commercial.AccessTarget) {
	b := httpserver.OpenQuery(r)
	q := roleQuery(r, b)
	if !b.ValidFields(w) {
		return
	}
	out, err := c.Auth.PolicyUsers(r.Context(), t, q)
	respond(w, out, err)
}

func (c Console) replaceUserPolicies(w http.ResponseWriter, r *http.Request, t commercial.AccessTarget) {
	b, ok := httpserver.ReadOpenBody(w, r, "ReplaceUserAccessPolicies", bodyLimit)
	if !ok {
		return
	}
	v := commercial.PolicyUserUpdate{Policies: optionalRoleStrings(b, "access_policy_ids", true), Accounts: optionalRoleStrings(b, "account_ids", false)}
	if !b.ValidFields(w) {
		return
	}
	out, err := c.Auth.Enterprise.SaveUserPolicies(r.Context(), t, r.PathValue("target_account_id"), v)
	respond(w, out, err)
}

func (c Console) whitelistConfig(w http.ResponseWriter, r *http.Request, t commercial.AccessTarget) {
	v, err := c.Auth.Enterprise.ResourceWhitelist(r.Context(), t, nil)
	respond(w, map[string]bool{"automatic_include_workspace_members": v.Automatic}, err)
}
func (c Console) resourceWhitelist(w http.ResponseWriter, r *http.Request, t commercial.AccessTarget) {
	var v commercial.ResourceWhitelist
	var err error
	if r.Method == http.MethodGet {
		v, err = c.Auth.Enterprise.ResourceWhitelist(r.Context(), t, nil)
	} else {
		b, ok := httpserver.ReadOpenBody(w, r, "_ResourceAccessScopeRequest", bodyLimit)
		if !ok {
			return
		}
		automatic := b.Bool("automatic_include_workspace_members", true)
		if !b.ValidFields(w) {
			return
		}
		v, err = c.Auth.UpdateWhitelist(r.Context(), t, *automatic)
	}
	respond(w, map[string][]string{"account_ids": v.Accounts}, err)
}
