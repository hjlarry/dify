package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) roster(mux *http.ServeMux) {
	a.agentEditor(mux)
	a.externalAgents(mux)
	for _, method := range []string{"GET", "POST", "DELETE"} {
		a.handle(mux, method, "/agent/{agent}/difyctl-pat", "", false, a.agentPAT)
	}
	a.handle(mux, "GET", "/agent/{agent}/logs/{conversation}/messages", "", false, a.agentLogs)
	a.handle(mux, "GET", "/agent/{agent}/logs", "", false, a.agentLogs)
	a.handle(mux, "GET", "/agent/{agent}/statistics/summary", "", false, a.agentStatistics)
	a.handle(mux, "GET", "/agent/{agent}/log-sources", "", false, a.logSources)
	a.handle(mux, "GET", "/agent", "", false, a.agentList)
	a.handle(mux, "GET", "/agent/invite-options", "", false, a.agentInvite)
	a.handle(mux, "GET", "/agent/{agent}/referencing-workflows", "", false, a.agentReferences)
	a.handle(mux, "POST", "/agent", "", false, a.agentResource)
	a.handle(mux, "POST", "/agent/{agent}/copy", "", false, a.copyAgent)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		a.handle(mux, method, "/agent/{agent}", "", false, a.agentResource)
	}
}

func (a API) agentResource(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	sc.Agent = r.PathValue("agent")
	scene := map[string]string{"GET": "agent_preview", "POST": "agent_create", "PUT": "agent_edit", "DELETE": "agent_delete"}[r.Method]
	if err := a.Service.AgentAccess(ctx, sc, scene, r.Method != "GET"); err != nil {
		return err
	}
	status := 200
	var err error
	if r.Method == "GET" {
		if err = a.Service.Auth.CheckLicense(ctx); err != nil {
			return err
		}
	}
	if r.Method == "PUT" || r.Method == "DELETE" {
		sc.App, err = a.Service.Apps.AgentApplication(ctx, sc.Tenant, sc.Agent)
		if errors.Is(err, domain.ErrMissing) {
			return domain.ErrAgentMissing
		}
		if err != nil {
			return err
		}
		if r.Method == "DELETE" {
			if err = a.Service.Delete(ctx, sc); err != nil {
				return err
			}
			w.WriteHeader(204)
			return nil
		}
	}
	if r.Method == "POST" || r.Method == "PUT" {
		var m domain.AgentMetadata
		if !httpserver.DecodeJSON(w, r, &m, bodyLimit) {
			return nil
		}
		if err = m.Validate(); err != nil {
			return err
		}
		if r.Method == "POST" {
			m.AnswerIcon, m.MaxActive = false, nil
			sc, err = a.Service.CreateAgent(ctx, sc, m)
			status = 201
		} else {
			if m.Role != nil {
				role := m.AgentRole()
				m.Role = &role
			}
			patch := fullPatch(m.Metadata)
			_, err = a.Service.Apps.WriteSettings(ctx, sc, domain.SettingsChange{Mode: "agent", AgentID: sc.Agent, Info: &patch, Role: m.Role})
		}
		if err != nil {
			return err
		}
	}
	doc, err := a.Service.AgentDetail(ctx, sc)
	if err != nil {
		return err
	}
	if err := a.prepareDetail(r, sc.Tenant, doc); err != nil {
		return err
	}
	httpserver.WriteJSON(w, status, doc)
	return nil
}

func (a API) agentInvite(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := r.URL.Query()
	f := domain.Filter{Search: q.Get("keyword")}
	sc.App = q.Get("app_id")
	var err error
	if f.Page, err = integer(q.Get("page"), 1, 1<<30); err != nil {
		return err
	}
	if f.Limit, err = integer(q.Get("limit"), 20, 100); err != nil {
		return err
	}
	if f.Tags, err = ids(q["tag_ids"]); err != nil || len(f.Tags) != len(q["tag_ids"]) {
		return domain.ErrInvalid
	}
	if _, err = a.Service.AgentVisibility(r.Context(), sc, &f); err != nil {
		return err
	}
	page, err := a.Service.Apps.InviteAgents(r.Context(), sc, f)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, page)
	return nil
}

func (a API) agentReferences(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	ctx := r.Context()
	if err := a.Service.AgentAccess(ctx, sc, "agent_preview", false); err != nil {
		return err
	}
	var f domain.Filter
	if _, err := a.Service.AgentVisibility(ctx, sc, &f); err != nil {
		return err
	}
	refs, err := a.Service.Apps.AgentReferences(ctx, sc, f, []string{sc.Agent})
	if err != nil {
		return err
	}
	ref, ok := refs[sc.Agent]
	if !ok {
		return domain.ErrAgentMissing
	}
	httpserver.WriteJSON(w, 200, ref)
	return nil
}

func (a API) agentList(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	f, err := appListFilter(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	if q.Has("publication_status") {
		status := q.Get("publication_status")
		if status != "drafts" && status != "published" {
			return domain.ErrInvalid
		}
		published := status == "published"
		f.Published = &published
	}
	page, err := a.Service.AgentList(r.Context(), sc, f)
	if err != nil {
		return err
	}
	if err := a.prepareIcons(r, sc.Tenant, page.Data); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, page)
	return nil
}

func (a API) copyAgent(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	if err := a.Service.AgentAccess(ctx, sc, "agent_create", true); err != nil {
		return err
	}
	sc.Agent = r.PathValue("agent")
	if err := a.Service.AgentAccess(ctx, sc, "agent_preview", false); err != nil {
		return err
	}
	var input domain.AgentCopy
	if !httpserver.DecodeJSON(w, r, &input, bodyLimit) {
		return nil
	}
	v, err := a.Service.CopyAgent(ctx, sc, input)
	if err != nil {
		return err
	}
	if err := a.prepareDetail(r, sc.Tenant, v); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 201, v)
	return nil
}
