package transport

import (
	"math"
	"net/http"
	"strings"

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

func roleStrings(b *httpserver.OpenBody, key string) []string {
	raw, ok := b.Take(key, false)
	if !ok || raw == nil {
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
	ids := roleStrings(b, "role_ids")
	if !b.ValidFields(w) {
		return
	}
	out, err := c.Auth.ReplaceMemberRoles(r.Context(), sc, r.PathValue("member_id"), rbacLanguage(r), ids)
	respond(w, out, err)
}
