package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) consoleSuggested(w http.ResponseWriter, r *http.Request) {
	c, err := a.consoleCaller(r, "app_view_layout", false)
	if err != nil {
		reject(w, err)
		return
	}
	if !c.Valid() {
		httpserver.WriteError(w, 404, "not_found", "App mode does not support chat messages")
		return
	}
	a.suggested(w, r, c)
}

func (a API) suggested(w http.ResponseWriter, r *http.Request, c domain.Caller) {
	if !chatMode(w, c) {
		return
	}
	questions, err := a.Service.SuggestedQuestions(r.Context(), c, r.PathValue("answer"))
	if err != nil {
		if errors.Is(err, domain.ErrMessage) && c.Origin != "service-api" {
			httpserver.WriteError(w, 404, "not_found", "Message not found")
			return
		}
		reject(w, err)
		return
	}
	result := fields{"data": questions}
	if c.Origin == "service-api" {
		result["result"] = "success"
	}
	httpserver.WriteJSON(w, 200, result)
}
