package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func matchOpenMode(w http.ResponseWriter, actual, want string) bool {
	if actual == want || want == "regular" && actual != "agent" {
		return true
	}
	httpserver.WriteJSON(w, 422, domain.View{"code": "app_mode_mismatch", "status": 422,
		"message": "This op does not serve apps of this mode.", "hint": "describe.console_app shows the app's mode."})
	return false
}

func (a API) openSetting(kind, mode string) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, caller identity.OpenCaller) {
		if !matchOpenMode(w, caller.App.Mode, mode) {
			return
		}
		write := r.Method == http.MethodPatch
		scope, err := a.Service.OpenSettingScope(r.Context(), caller, kind, write)
		if err != nil {
			fail(w, err)
			return
		}
		var settings domain.OpenSettings
		if write {
			body, ok := httpserver.ReadOpenBody(w, r, "ServiceApiPatch", 1<<20)
			if !ok {
				return
			}
			enabled := body.Bool("enabled", true)
			if !body.Valid(w) {
				return
			}
			settings, err = a.Service.Apps.WriteSettings(r.Context(), scope, domain.SettingsChange{Mode: caller.App.Mode, AgentID: caller.App.AgentID, APIEnabled: enabled})
		} else {
			settings, err = a.Service.Apps.OpenSettings(r.Context(), scope, caller.App.Mode)
		}
		if err != nil {
			fail(w, err)
			return
		}
		api, web := a.appURLs(r)
		httpserver.WriteJSON(w, 200, openSettingData(settings, kind, caller.App.Mode, api, web))
	}
}

func openSettingData(s domain.OpenSettings, kind, mode, api, web string) domain.View {
	switch kind {
	case "app_info":
		return s.Info
	case "service_api":
		result := domain.View{"enabled": s.APIEnabled && s.Ready, "base_url": api}
		if mode == "agent" {
			result["access_ready"], result["api_rpm"], result["api_rph"] = s.Ready, s.RPM, s.RPH
		}
		return result
	}
	site := s.Site
	site["app_base_url"], site["enabled"], site["url"] = web, s.SiteEnabled && s.Ready, nil
	if mode == "agent" {
		site["access_ready"] = s.Ready
	}
	if code, _ := site["access_token"].(string); code != "" {
		segment := mode
		if mode != "agent" && mode != "workflow" {
			segment = "chat"
		}
		site["url"] = web + "/" + segment + "/" + code
	}
	return site
}
