package transport

import (
	"errors"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"net/http"
)

func (a API) recoverableUpgrades(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	if err := a.Service.Visibility(r.Context(), &scope, true); err != nil {
		return err
	}
	jobs, err := a.Service.Store.RecoverableUpgrades(r.Context(), scope)
	return respond(w, 200, object{"data": jobs}, err)
}
func (a API) upgradeStatus(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	job, err := a.Service.Store.UpgradeJob(r.Context(), scope, r.PathValue("upgrade"))
	return respond(w, 200, job, err)
}

func (a API) prepareUpgrade(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	out, err := a.Service.PrepareUpgrade(r.Context(), scope, a.Catalog)
	return respond(w, 200, out, err)
}

var errUpgradesOff = identity.Reject(404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")

func (a API) startUpgrade(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	body := object{}
	invalid := identity.Reject(400, "bad_request", "Invalid upgrade model selection")
	if isProductJSON(r) {
		var err error
		body, err = productObject(w, r)
		if err != nil || body == nil {
			return invalid
		}
	}
	choices, err := usecase.UpgradeChoices(body)
	if err != nil {
		return invalid
	}
	key := r.Header.Get("Idempotency-Key")
	if domain.ProductIdempotency(key) != nil {
		return identity.Reject(400, "bad_request", "A valid Idempotency-Key header is required")
	}
	if a.Service.Spaces == nil {
		return errUpgradesOff
	}
	job, err := a.Service.StartUpgrade(r.Context(), scope, a.Catalog, key, choices)
	var issues usecase.UpgradeIssues
	if errors.As(err, &issues) {
		httpserver.WriteJSON(w, 422, object{"code": "knowledge_fs_upgrade_models_unavailable", "status": 422, "message": issues.Error(), "details": object{"issues": issues}})
		return nil
	}
	return respond(w, 202, job, err)
}
func (a API) retryUpgrade(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	if a.Service.Spaces == nil {
		return errUpgradesOff
	}
	id := r.PathValue("upgrade")
	err := a.Service.Store.RetryUpgrade(r.Context(), scope, id)
	return respond(w, 202, object{"id": id, "status": "queued"}, err)
}
