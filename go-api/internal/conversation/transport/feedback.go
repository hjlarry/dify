package transport

import (
	"errors"
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) feedback(w http.ResponseWriter, r *http.Request, c domain.Caller, b payload) {
	err := a.Service.Store.Feedback(r.Context(), c, r.PathValue("message"), b.Rating, b.Content)
	feedbackResult(w, err)
}

func feedbackResult(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrRating):
		httpserver.WriteError(w, 400, "message_feedback_rating_required", err.Error())
	case errors.Is(err, domain.ErrInvalid):
		httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid rating.")
	case err != nil:
		reject(w, err)
	default:
		httpserver.WriteJSON(w, 200, fields{"result": "success"})
	}
}
func optional(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func iso(t time.Time) string {
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format("2006-01-02T15:04:05.000000")
}

func (a API) feedbacks(w http.ResponseWriter, r *http.Request) {
	c := subject(r)
	page, ok := number(w, r, "page", 1, 1<<31-1)
	if !ok {
		return
	}
	limit, ok := number(w, r, "limit", 20, 101)
	if !ok {
		return
	}
	rows, err := a.Service.Store.Feedbacks(r.Context(), c.Tenant, c.App, page, limit)
	if err != nil {
		reject(w, err)
		return
	}
	result := make([]fields, len(rows))
	for i, f := range rows {
		result[i] = fields{"id": f.ID, "app_id": f.AppID, "conversation_id": f.ConversationID, "message_id": f.MessageID, "rating": f.Rating, "content": f.Content, "from_source": f.FromSource, "from_account_id": optional(f.Account), "from_end_user_id": optional(f.EndUser), "created_at": iso(f.CreatedAt.Time), "updated_at": iso(f.UpdatedAt.Time)}
	}
	httpserver.WriteJSON(w, 200, fields{"data": result})
}
