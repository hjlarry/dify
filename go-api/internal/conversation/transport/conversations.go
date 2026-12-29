package transport

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) conversationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/conversations/{conversation}/variables", a.query(a.variables))
	mux.HandleFunc("PUT /v1/conversations/{conversation}/variables/{variable}", a.withBody(a.updateVariable))
	mux.HandleFunc("GET /v1/conversations", a.query(a.conversations))
	mux.HandleFunc("DELETE /v1/conversations/{conversation}", a.withBody(a.remove))
	mux.HandleFunc("POST /v1/conversations/{conversation}/name", a.withBody(a.rename))
}

func (a API) query(next func(http.ResponseWriter, *http.Request, domain.Caller)) http.HandlerFunc {
	return a.Tokens.Handler(true, func(r *http.Request) (string, error) { return r.URL.Query().Get("user"), nil }, func(w http.ResponseWriter, r *http.Request) { next(w, r, subject(r)) })
}

func number(w http.ResponseWriter, r *http.Request, key string, fallback, max int) (int, bool) {
	q := r.URL.Query()
	if !q.Has(key) {
		return fallback, true
	}
	n, err := strconv.Atoi(q.Get(key))
	if err != nil || n < 1 || n > max {
		httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid "+key+".")
		return 0, false
	}
	return n, true
}

func conversationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrConversation):
		httpserver.WriteError(w, 404, "conversation_not_found", "The conversation was not found for this user and app.")
	case errors.Is(err, domain.ErrVariable):
		httpserver.WriteError(w, 404, "conversation_variable_not_found", err.Error())
	case errors.Is(err, domain.ErrCursor):
		httpserver.WriteError(w, 404, "conversation_cursor_not_found", domain.ErrCursor.Error())
	case errors.Is(err, domain.ErrNoSource):
		httpserver.WriteError(w, 404, "conversation_first_message_not_found", domain.ErrNoSource.Error())
	default:
		reject(w, err)
	}
}

func (a API) conversationView(r *http.Request, caller domain.Caller, c domain.Conversation) (fields, error) {
	inputs, err := a.Service.Inputs(r.Context(), caller, c.ID, c.Inputs)
	if err != nil {
		return nil, err
	}
	var intro any
	if c.HasIntro {
		intro = c.Introduction
	}
	return fields{"id": c.ID, "name": c.Name, "inputs": inputs, "status": c.Status, "introduction": intro, "created_at": c.Created.Unix(), "updated_at": c.Updated.Unix()}, nil
}

func (a API) conversations(w http.ResponseWriter, r *http.Request, c domain.Caller) {
	if !chatMode(w, c) {
		return
	}
	q := r.URL.Query()
	limit, ok := number(w, r, "limit", 20, 100)
	if !ok {
		return
	}
	sort := q.Get("sort_by")
	if sort == "" {
		sort = "-updated_at"
	}
	rows, more, err := a.Service.Store.Conversations(r.Context(), c, sort, q.Get("last_id"), limit)
	if err != nil {
		if errors.Is(err, domain.ErrInvalid) {
			httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid sort_by.")
			return
		}
		conversationError(w, err)
		return
	}
	data := make([]fields, len(rows))
	for i, row := range rows {
		data[i], err = a.conversationView(r, c, row)
		if err != nil {
			reject(w, err)
			return
		}
	}
	httpserver.WriteJSON(w, 200, fields{"limit": limit, "has_more": more, "data": data})
}

func (a API) remove(w http.ResponseWriter, r *http.Request, c domain.Caller, _ payload) {
	if !chatMode(w, c) {
		return
	}
	if err := a.Service.DeleteConversation(r.Context(), c, r.PathValue("conversation")); err != nil {
		conversationError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a API) rename(w http.ResponseWriter, r *http.Request, c domain.Caller, b payload) {
	if !chatMode(w, c) {
		return
	}
	if !b.Automatic && strings.TrimSpace(b.Name) == "" {
		httpserver.WriteError(w, 422, "unprocessable_entity", "name is required when auto_generate is false")
		return
	}
	row, err := a.Service.Rename(r.Context(), c, r.PathValue("conversation"), b.Name, b.Automatic)
	if err != nil {
		conversationError(w, err)
		return
	}
	item, err := a.conversationView(r, c, row)
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, item)
}

func (a API) messages(w http.ResponseWriter, r *http.Request, c domain.Caller) {
	if !chatMode(w, c) {
		return
	}
	q := r.URL.Query()
	if !q.Has("conversation_id") {
		httpserver.MissingFields(w, "conversation_id")
		return
	}
	limit, ok := number(w, r, "limit", 20, 100)
	if !ok {
		return
	}
	page, err := a.Service.Messages(r.Context(), c, q.Get("conversation_id"), q.Get("first_id"), limit)
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, page)
}
func validVariableName(name string) bool {
	if len(name) == 0 || utf8.RuneCountInString(name) > 255 {
		return false
	}
	lower := strings.ToLower(name)
	if strings.Contains(lower, "--") || strings.Contains(lower, "xp_") || strings.Contains(lower, "sp_") {
		return false
	}
	found := false
	for _, r := range name {
		if r == '_' || r == '-' || r == '.' {
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			return false
		}
		found = true
	}
	return found
}

func (a API) variables(w http.ResponseWriter, r *http.Request, c domain.Caller) {
	if !legacyChatMode(w, c) {
		return
	}
	n, ok := number(w, r, "limit", 20, 100)
	if !ok {
		return
	}
	q := r.URL.Query()
	name := q.Get("variable_name")
	if q.Has("variable_name") && !validVariableName(name) {
		httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid variable_name.")
		return
	}
	page, more, err := a.Service.Store.Variables(r.Context(), c, r.PathValue("conversation"), name, q.Get("last_id"), n)
	if err != nil {
		conversationError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, fields{"data": page, "has_more": more, "limit": n})
}

func (a API) updateVariable(w http.ResponseWriter, r *http.Request, c domain.Caller, b payload) {
	if !legacyChatMode(w, c) {
		return
	}
	if len(b.Value) == 0 {
		httpserver.MissingFields(w, "value")
		return
	}
	v, err := a.Service.Store.ChangeVariable(r.Context(), c, r.PathValue("conversation"), r.PathValue("variable"), b.Value)
	if err != nil {
		conversationError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, v)
}
