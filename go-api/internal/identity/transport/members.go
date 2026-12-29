package transport

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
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
