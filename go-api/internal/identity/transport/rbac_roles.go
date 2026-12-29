package transport

import (
	"math"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func rbacLanguage(r *http.Request) string {
	switch lang := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("language"))); lang {
	case "en", "ja", "zh":
		return lang
	}
	return ""
}

func roleQuery(r *http.Request, b *httpserver.OpenBody) commercial.RoleQuery {
	key := func(first, alias string) string {
		if r.URL.Query().Has(first) {
			return first
		}
		return alias
	}
	return commercial.RoleQuery{Page: b.QueryInt(key("page", "page_number"), 0, 1, math.MaxInt32),
		Limit: b.QueryInt(key("limit", "results_per_page"), 0, 1, 99999), Reverse: b.Bool("reverse", false), Language: rbacLanguage(r)}
}

func (c Console) roles(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	b := httpserver.OpenQuery(r)
	q := roleQuery(r, b)
	owner := b.QueryInt("include_owner", 0, 0, 1)
	q.IncludeOwner = &owner
	if !b.ValidFields(w) {
		return
	}
	out, err := c.Auth.ListRoles(r.Context(), sc, q)
	respond(w, out, err)
}

func (c Console) memberRoles(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	out, err := c.Auth.MemberRoles(r.Context(), sc, r.PathValue("member_id"), rbacLanguage(r))
	respond(w, out, err)
}

func roleStrings(b *httpserver.OpenBody, key string, allowNull bool) []string {
	ids := optionalRoleStrings(b, key, allowNull)
	if ids == nil {
		return []string{}
	}
	return ids
}

func optionalRoleStrings(b *httpserver.OpenBody, key string, allowNull bool) []string {
	raw, ok := b.Take(key, false)
	if !ok {
		return nil
	}
	if raw == nil && allowNull {
		return []string{}
	}
	items, ok := raw.([]any)
	if !ok {
		b.Reject(key, "list_type", "Input should be a valid list")
		return nil
	}
	values := make([]string, len(items))
	for i, item := range items {
		value, ok := item.(string)
		if !ok {
			b.RejectAt([]any{key, i}, "string_type", "Input should be a valid string")
			continue
		}
		values[i] = value
	}
	return values
}

func (c Console) replaceMemberRoles(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	b, ok := httpserver.ReadOpenBody(w, r, "_ReplaceMemberRolesRequest", bodyLimit)
	if !ok {
		return
	}
	ids := roleStrings(b, "role_ids", true)
	if !b.ValidFields(w) {
		return
	}
	out, err := c.Auth.ReplaceMemberRoles(r.Context(), sc, r.PathValue("member_id"), rbacLanguage(r), ids)
	respond(w, out, err)
}

func (c Console) permissionCatalog(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sc, _ := domain.Console(r.Context())
		out, err := c.Auth.Enterprise.PermissionCatalog(r.Context(), sc.ID, sc.AccountID, kind, rbacLanguage(r), c.Auth.Config.BillingEnabled)
		respond(w, out, err)
	}
}

func (c Console) roleMembers(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	id, err := uuid.Parse(r.PathValue("role_id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	b := httpserver.OpenQuery(r)
	q := roleQuery(r, b)
	if !b.ValidFields(w) {
		return
	}
	out, err := c.Auth.Enterprise.RoleMembers(r.Context(), sc.ID, id.String(), q)
	respond(w, out, err)
}

func (c Console) roleItem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, _ := domain.Console(ctx)
	id := r.PathValue("role_id")
	if id != "" {
		v, err := uuid.Parse(id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		id = v.String()
	}
	if err := c.Auth.CheckRoleManagement(ctx, sc, r.Method != http.MethodGet); err != nil {
		WriteError(w, err)
		return
	}
	lang := rbacLanguage(r)
	switch r.Method {
	case http.MethodGet:
		out, err := c.Auth.Enterprise.WorkspaceRole(ctx, sc.ID, sc.AccountID, id, lang, c.Auth.Config.BillingEnabled)
		respond(w, out, err)
	case http.MethodDelete:
		err := c.Auth.DeleteRole(ctx, sc, id, lang)
		respond(w, map[string]string{"result": "success"}, err)
	default:
		var out commercial.RBACRole
		var err error
		if r.Method == http.MethodPost && id != "" {
			b, ok := httpserver.ReadOpenBody(w, r, "CopyRoleParam", bodyLimit)
			if !ok {
				return
			}
			copyMembers := b.BoolDefault("copy_member", true)
			if !b.ValidFields(w) {
				return
			}
			out, err = c.Auth.Enterprise.CopyRole(ctx, sc.ID, sc.AccountID, id, lang, copyMembers)
		} else {
			b, ok := httpserver.ReadOpenBody(w, r, "_RoleUpsertRequest", bodyLimit)
			if !ok {
				return
			}
			name := b.String("name", true, 0)
			description := b.StringDefault("description", "", 0)
			keys := roleStrings(b, "permission_keys", false)
			if !b.ValidFields(w) {
				return
			}
			out, err = c.Auth.SaveRole(ctx, sc, id, lang, commercial.RoleMutation{Name: *name, Description: description, Keys: keys})
		}
		if err != nil {
			WriteError(w, err)
			return
		}
		status := 200
		if r.Method == http.MethodPost {
			status = 201
		}
		httpserver.WriteJSON(w, status, out)
	}
}
