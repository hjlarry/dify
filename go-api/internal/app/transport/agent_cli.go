package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) agentPAT(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	ctx := r.Context()
	editing := r.Method == "POST" || r.Method == "DELETE"
	scene := "agent_preview"
	if editing {
		scene = "agent_edit"
	}
	if err := a.Service.AgentAccess(ctx, sc, scene, editing); err != nil {
		return err
	}
	var status domain.AgentPATStatus
	var err error
	if editing {
		status, err = a.Service.RotateAgentPAT(ctx, sc, r.Method == "POST")
	} else {
		status, err = a.Service.Apps.AgentPAT(ctx, sc)
	}
	if err != nil {
		return err
	}
	out := map[string]any{"enabled": status.Enabled}
	if status.Enabled {
		out["status"], out["secret_last_four"], out["last_used_at"] = status.Health, status.LastFour, status.Used
		out["is_owner"], out["issuer_name"] = status.Owner, status.Issuer
	}
	httpserver.WriteJSON(w, 200, out)
	return nil
}
