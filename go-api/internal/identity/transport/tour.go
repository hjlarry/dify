package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c Console) tour(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, _ := domain.Console(ctx)
	if r.Method == http.MethodGet {
		cfg := c.Auth.Config
		rollout := domain.TourRollout{Cloud: cfg.Edition == "CLOUD"}
		if cfg.Tour {
			rollout.StartedAt = cfg.TourStartedAt
		}
		state, err := c.Auth.Accounts.AccountTour(ctx, sc, rollout)
		respond(w, state.Result(), err)
		return
	}
	var fields map[string]*string
	if !decodeConsoleForm(w, r, &fields) {
		return
	}
	for k := range fields {
		if k != "action" && k != "task_id" {
			invalid(w, "Invalid request parameters.")
			return
		}
	}
	p := domain.TourPatch{Task: fields["task_id"]}
	if action := fields["action"]; action != nil {
		p.Action = *action
	}
	if !p.Valid() {
		invalid(w, "Invalid request parameters.")
		return
	}
	state, err := c.Auth.Accounts.PatchAccountTour(ctx, sc, p)
	respond(w, state.Result(), err)
}
