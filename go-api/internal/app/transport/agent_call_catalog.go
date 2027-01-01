package transport

import (
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) callRoutes(mux *http.ServeMux, base, scene string) {
	a.handle(mux, "GET", base+"/candidates", "", false, a.composerCandidates)
	for suffix, action := range map[string]string{"": "list", "/references": "references", "/{kind}/{target}/card": "card"} {
		a.handle(mux, "GET", base+"/call-agents"+suffix, scene, false, func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
			ctx := r.Context()
			sc.Agent = r.PathValue("agent")
			if sc.Agent != "" {
				if err := a.Service.AgentAccess(ctx, sc, "agent_edit", true); err != nil {
					return err
				}
			}
			query := usecase.CallCatalogQuery{Action: action, Node: r.PathValue("node")}
			switch action {
			case "list":
				q := r.URL.Query()
				if q.Has("kind") && !domain.CallKind(q.Get("kind")) || utf8.RuneCountInString(q.Get("keyword")) > 100 {
					return domain.ErrInvalid
				}
				page, err := integer(q.Get("page"), 1, 10000)
				if err != nil {
					return err
				}
				limit, err := integer(q.Get("limit"), 20, 100)
				if err != nil {
					return err
				}
				query.Filter = domain.Filter{CallKind: q.Get("kind"), Search: q.Get("keyword"), Page: page, Limit: limit}
			case "card":
				id, err := uuid.Parse(r.PathValue("target"))
				if err != nil || !domain.CallKind(r.PathValue("kind")) {
					return domain.ErrCallCard
				}
				query.Target = id.String()
				query.Filter.CallKind = r.PathValue("kind")
			}
			v, err := a.Service.CallCatalog(ctx, sc, query)
			if err != nil {
				return err
			}
			httpserver.WriteJSON(w, 200, v)
			return nil
		})
	}
}

func (a API) composerCandidates(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	if sc.Agent != "" {
		if err := a.Service.AgentAccess(r.Context(), sc, "agent_preview", false); err != nil {
			return err
		}
	}
	v, err := a.Service.ComposerCandidates(r.Context(), sc, r.PathValue("node"))
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, v)
	return nil
}
