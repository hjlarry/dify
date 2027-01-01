package transport

import (
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) externalAgents(mux *http.ServeMux) {
	a.externalWrites(mux)
	a.externalTests(mux)
	a.externalObservability(mux)
	a.handle(mux, "GET", "/external-agents/capabilities", "", false, a.externalCapabilities)
	a.handle(mux, "GET", "/external-agents", "", false, a.externalRoster)
	a.handle(mux, "GET", "/external-agents/{agent}", "", false, a.externalDetail)
	a.handle(mux, "GET", "/external-agents/{agent}/references", "", false, a.externalReferences)
	a.handle(mux, "GET", "/external-agent-operations/{operation}", "", false, a.externalOperation)
}

func (a API) externalCapabilities(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := r.URL.Query()
	if q.Has("agent_id") {
		id, err := uuid.Parse(q.Get("agent_id"))
		if err != nil {
			return domain.ErrInvalid
		}
		sc.Agent = id.String()
	}
	if len(q) > 0 && (sc.Agent == "" || len(q) != 1) {
		return domain.ErrInvalid
	}
	profile, err := a.Service.ExternalCapabilities(r.Context(), sc)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, http.StatusOK, profile)
	return nil
}

func (a API) externalRoster(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := r.URL.Query()
	var f domain.ExternalFilter
	var err error
	for k := range q {
		switch k {
		case "page", "limit", "sort_by", "sort_order", "keyword", "connected_by_me", "enabled", "tag_ids":
		default:
			return domain.ErrInvalid
		}
	}
	if f.Page, err = integer(q.Get("page"), 1, 1<<30); err != nil {
		return err
	}
	if f.Limit, err = integer(q.Get("limit"), 20, 100); err != nil {
		return err
	}
	if f.Tags, err = ids(q["tag_ids"]); err != nil || len(f.Tags) != len(q["tag_ids"]) {
		return domain.ErrInvalid
	}
	f.Search, f.Sort = q.Get("keyword"), q.Get("sort_by")
	if utf8.RuneCountInString(f.Search) > 255 || f.Sort != "" && f.Sort != "created_at" && f.Sort != "updated_at" {
		return domain.ErrInvalid
	}
	switch q.Get("sort_order") {
	case "asc":
		f.Ascending = true
	case "", "desc":
	default:
		return domain.ErrInvalid
	}
	if q.Has("connected_by_me") {
		if f.OnlyMine, err = strconv.ParseBool(q.Get("connected_by_me")); err != nil {
			return domain.ErrInvalid
		}
	}
	if q.Has("enabled") {
		enabled, err := strconv.ParseBool(q.Get("enabled"))
		if err != nil {
			return domain.ErrInvalid
		}
		f.Enabled = &enabled
	}
	page, err := a.Service.ExternalRoster(r.Context(), sc, f)
	if err != nil {
		return err
	}
	if err = a.externalIcons(r, sc.Tenant, page.Items); err != nil {
		return err
	}
	httpserver.WriteJSON(w, http.StatusOK, page)
	return nil
}

func (a API) externalDetail(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	asset, connection, err := a.Service.ExternalDetail(r.Context(), sc)
	if err != nil {
		return err
	}
	if err = a.externalIcons(r, sc.Tenant, []domain.View{asset}); err != nil {
		return err
	}
	httpserver.WriteJSON(w, http.StatusOK, domain.View{"asset": asset, "connection": connection})
	return nil
}

func (a API) externalReferences(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	refs, active, err := a.Service.ExternalReferences(r.Context(), sc)
	if err != nil {
		return err
	}
	if err = a.externalIcons(r, sc.Tenant, refs); err != nil {
		return err
	}
	httpserver.WriteJSON(w, http.StatusOK, domain.View{"apps": refs, "may_have_in_flight": active})
	return nil
}

func (a API) externalOperation(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	op, err := uuid.Parse(r.PathValue("operation"))
	if err != nil {
		return domain.ErrMissing
	}
	if _, err = a.Service.ExternalAccess(r.Context(), sc, true, false); err != nil {
		return err
	}
	result, err := a.Service.Apps.ExternalOperation(r.Context(), sc, op.String())
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, http.StatusOK, result)
	return nil
}
