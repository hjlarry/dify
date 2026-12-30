package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"net/http"
)

func (a API) registerSpaceSettings(mux *http.ServeMux) {
	for _, route := range []struct{ path, op, reply string }{
		{"/settings", "getSettings", "SettingsResponse"},
		{"/settings/migrations/{migration_id}", "getProfileMigration", "ProfileMigrationResponse"},
	} {
		read := a.productRead(route.op, "", "", route.reply)
		mux.HandleFunc("GET "+productSpace+route.path, a.consoleProduct(read, false))
		mux.HandleFunc("GET "+serviceSpace+route.path, a.serviceProduct(read))
	}
	mux.HandleFunc("PATCH "+productSpace+"/settings", a.consoleProduct(a.updateSpaceSettings, true))
	mux.HandleFunc("PATCH "+serviceSpace+"/settings", a.serviceProduct(a.updateSpaceSettings))
}

func (a API) updateSpaceSettings(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	raw, err := productBody(w, r)
	if err != nil {
		return err
	}
	result, err := a.Service.UpdateSpaceSettings(r.Context(), t, raw)
	status := 200
	if t.Channel == "service" && result["migration"] != nil {
		status = 202
	}
	return respond(w, status, result, err)
}
