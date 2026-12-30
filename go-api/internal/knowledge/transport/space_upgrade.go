package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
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
