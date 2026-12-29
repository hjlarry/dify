package transport

import (
	"net/http"
	"net/url"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func chatLogFilter(q url.Values) (domain.ChatLogFilter, error) {
	f := domain.ChatLogFilter{Keyword: q.Get("keyword")}
	var err error
	f.Page, err = integer(q.Get("page"), 1, 99999)
	if err != nil || q.Has("page") && q.Get("page") == "" {
		return f, domain.ErrInvalid
	}
	f.Limit, err = integer(q.Get("limit"), 20, 100)
	if err != nil || q.Has("limit") && q.Get("limit") == "" {
		return f, domain.ErrInvalid
	}
	order := q.Get("sort_by")
	if !q.Has("sort_by") {
		order = "-updated_at"
	}
	switch order {
	case "created_at", "-created_at", "updated_at", "-updated_at":
		f.Created = order == "created_at" || order == "-created_at"
		f.Ascending = order[0] != '-'
	default:
		return f, domain.ErrInvalid
	}
	if q.Has("annotation_status") {
		switch q.Get("annotation_status") {
		case "annotated":
			f.Annotated = true
		case "all", "not_annotated":
		default:
			return f, domain.ErrInvalid
		}
	}
	for key, dst := range map[string]*[]string{"end_user_ids": &f.Users, "account_ids": &f.Accounts} {
		if len(q[key]) > 100 {
			return f, domain.ErrInvalid
		}
		for _, raw := range q[key] {
			id, err := uuid.Parse(raw)
			if err != nil {
				return f, domain.ErrInvalid
			}
			*dst = append(*dst, id.String())
		}
	}
	return f, nil
}

func (a API) chatLog(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	mode, err := a.Service.Apps.ConsoleMode(ctx, sc)
	if err != nil {
		return err
	}
	if !domain.ChatMode(mode) {
		return domain.ErrConsoleApp
	}
	if id := r.PathValue("conversation"); id != "" {
		if uuid.Validate(id) != nil {
			return domain.ErrChatLog
		}
		data, err := a.Service.Apps.ChatLog(ctx, sc, mode, id)
		if err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, data)
		return nil
	}
	q := r.URL.Query()
	f, err := chatLogFilter(q)
	if err != nil {
		return err
	}
	f.Mode = mode
	f.Dates, err = a.Service.ChatLogDates(ctx, sc, q.Get("start"), q.Get("end"))
	if err != nil {
		return err
	}
	page, err := a.Service.Apps.ChatLogs(ctx, sc, f)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, page)
	return nil
}
