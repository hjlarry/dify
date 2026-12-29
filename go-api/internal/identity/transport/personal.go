package transport

import (
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const personalPath = prefix + "account/personal-access-token"

func (c Console) registerPersonal(mux *http.ServeMux) {
	mux.HandleFunc("GET "+personalPath+"-resources", c.personal(c.personalCandidates))
	mux.HandleFunc("GET "+personalPath+"-workspaces", c.personal(c.personalCandidates))
}

// This API manages the signed-in account's credentials, even for accounts
// that have left every workspace. Never accept a bearer in place of a cookie.
func (c Console) personal(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		account, err := c.Auth.PersonalAccount(r.Context(), c.cookie(r, "access_token"), r.Header.Get("X-CSRF-Token"), c.cookie(r, "csrf_token"))
		if err != nil {
			WriteError(w, err)
			return
		}
		next(w, r, account)
	}
}

func personalPagination(r *http.Request, field string, start int) (int, int, bool) {
	q := r.URL.Query()
	index, limit := start, 20
	var err error
	if q.Has(field) {
		index, err = strconv.Atoi(q.Get(field))
		if err != nil {
			return 0, 0, false
		}
	}
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
	}
	return index, limit, err == nil && index >= start && index <= 1<<31-1 && limit >= 1 && limit <= 100
}

func personalPage[T any](w http.ResponseWriter, data []T, cursor, limit int, err error) {
	if err != nil {
		WriteError(w, err)
		return
	}
	var next *int
	end := cursor + limit
	if len(data) > end {
		next = &end
	}
	httpserver.WriteJSON(w, 200, map[string]any{"data": data[min(cursor, len(data)):min(end, len(data))], "next_cursor": next, "has_more": next != nil})
}

func (c Console) personalCandidates(w http.ResponseWriter, r *http.Request, account string) {
	q := r.URL.Query()
	cursor, limit, ok := personalPagination(r, "cursor", 0)
	keyword, kind := q.Get("keyword"), q.Get("resource_type")
	if !ok || utf8.RuneCountInString(keyword) > 100 {
		invalid(w, "Invalid pagination or keyword.")
		return
	}
	if r.URL.Path == personalPath+"-workspaces" {
		rows, err := c.Auth.PersonalWorkspaces(r.Context(), account, keyword)
		personalPage(w, rows, cursor, limit, err)
		return
	}
	if q.Has("resource_type") && kind != "app" && kind != "dataset" {
		invalid(w, "Invalid resource type.")
		return
	}
	rows, err := c.Auth.PersonalResources(r.Context(), account, domain.PersonalFilter{Kind: kind, Keyword: keyword, Limit: cursor + limit + 1})
	personalPage(w, rows, cursor, limit, err)
}
