package transport

import (
	"net/http"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) getSpace(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	result, err := a.Service.SpaceDetail(r.Context(), user.ID, user.AccountID, r.PathValue("control_space_id"))
	return respond(w, 200, result, err)
}

func (a API) listSpaces(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	f := domain.SpaceFilter{Tenant: user.ID, Account: user.AccountID, Page: 1, Limit: 20}
	for key, values := range r.URL.Query() {
		switch key {
		case "creator_ids", "tag_ids":
			if len(values) > 100 {
				return domain.ErrProductRequest
			}
			for _, id := range values {
				if id == "" || utf8.RuneCountInString(id) > 255 {
					return domain.ErrProductRequest
				}
			}
			if key == "creator_ids" {
				f.Creators = values
			} else {
				f.Tags = values
			}
		case "query":
			f.Search = values[0]
			if utf8.RuneCountInString(f.Search) > 255 {
				return domain.ErrProductRequest
			}
		case "page", "limit":
			value, err := httpserver.OpenInteger(values[0])
			if err != nil {
				return domain.ErrProductRequest
			}
			if key == "page" {
				f.Page = value
			} else {
				f.Limit = value
			}
		default:
			return domain.ErrProductRequest
		}
	}
	result, err := a.Service.ListSpaces(r.Context(), f)
	return respond(w, 200, result, err)
}
