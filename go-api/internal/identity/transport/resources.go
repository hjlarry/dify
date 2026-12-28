package transport

import (
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) resourceTokens(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	s, _ := domain.Console(ctx)
	if s.Role != "owner" {
		WriteError(w, domain.ErrTokenOwner)
		return
	}
	id, rel := r.PathValue("tokenID"), r.PathValue("relationID")
	if id != "" && uuid.Validate(id) != nil || rel != "" && uuid.Validate(rel) != nil {
		WriteError(w, domain.ErrTokenMissing)
		return
	}
	switch r.Method {
	case "GET", "HEAD":
		q := r.URL.Query()
		page, limit := 1, 20
		if q.Has("page") {
			page, _ = strconv.Atoi(q.Get("page"))
		}
		if q.Has("limit") {
			limit, _ = strconv.Atoi(q.Get("limit"))
		}
		keyword := q.Get("keyword")
		if page < 1 || page > 1<<31-1 || limit < 1 || limit > 100 || q.Has("keyword") && keyword == "" || utf8.RuneCountInString(keyword) > 100 {
			invalid(w, "Invalid pagination or keyword.")
			return
		}
		rows, total, err := c.Auth.Accounts.TokenPage(ctx, s, keyword, page, limit)
		respond(w, map[string]any{"data": rows, "page": page, "limit": limit, "total": total, "has_more": int64(page)*int64(limit) < total}, err)
	case "POST", "PATCH":
		var in domain.TokenChange
		if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
			return
		}
		rows, err := c.Auth.Accounts.SaveToken(ctx, s, id, in)
		if err != nil {
			WriteError(w, err)
			return
		}
		if id == "" {
			httpserver.WriteJSON(w, 201, map[string]any{"token": rows[0].Token, "data": rows})
		} else {
			httpserver.WriteJSON(w, 200, map[string]any{"data": rows, "page": 1, "limit": len(rows), "total": len(rows), "has_more": false})
		}
	case "DELETE":
		if err := c.Auth.Accounts.RevokeToken(ctx, s, id, rel); err != nil {
			WriteError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
