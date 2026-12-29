package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) logSources(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	sc.Agent = r.PathValue("agent")
	sc, err := a.Service.MonitorAgent(ctx, sc, "agent_log_manage")
	if err != nil {
		return err
	}
	apps, err := a.Service.Apps.AgentLogApps(ctx, sc)
	if err != nil {
		return err
	}
	web, flows := []domain.View{}, []domain.View{}
	for _, app := range apps {
		if app.ID == sc.App {
			web = append(web, app.Source("direct:"+sc.App, "webapp", sc.App))
		} else {
			flows = append(flows, app.Source("workflow:"+app.ID, "workflow", app.ID))
		}
	}
	if len(web) == 0 {
		return domain.ErrAgentMissing
	}
	callers, err := a.Service.VisibleCallers(ctx, sc)
	if err != nil {
		return err
	}
	for _, caller := range callers {
		if caller.IconType != nil && *caller.IconType == "image" && caller.Icon != nil {
			link, err := a.Files.URL(*caller.Icon, "image", false)
			if err != nil {
				return err
			}
			caller.Icon = &link
		}
		web = append(web, caller.Source(a.Service.CallerSourceID(sc, caller.ID), "webapp", sc.App))
	}
	groups := []domain.View{{"type": "webapp", "label": "WEBAPP", "sources": web}, {"type": "workflow", "label": "WORKFLOW", "sources": flows}}
	httpserver.WriteJSON(w, 200, domain.View{"data": append(web, flows...), "groups": groups})
	return nil
}

func (a API) agentStatistics(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	q := r.URL.Query()
	report, err := a.Service.AgentStatistics(r.Context(), sc, q.Get("source"), q.Get("start"), q.Get("end"))
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, report)
	return nil
}
