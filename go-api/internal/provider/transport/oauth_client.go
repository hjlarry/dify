package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) registerOAuthClients(mux *http.ServeMux) {
	for _, path := range []string{"{provider}", "{author}/{plugin}/{provider}"} {
		oauth := "/console/api/oauth/plugin/" + path
		mux.HandleFunc("GET "+oauth+"/tool/authorization-url", a.protected("credential_manage", a.startOAuth(false)))
		mux.HandleFunc("GET "+oauth+"/tool/callback", a.finishOAuth(false))
		mux.HandleFunc("GET "+oauth+"/trigger/callback", a.finishOAuth(true))
		a.handle(mux, "GET", "trigger-provider/"+path+"/subscriptions/oauth/authorize", "", a.startOAuth(true))
		tool := "tool-provider/builtin/" + path + "/oauth/"
		trigger := "trigger-provider/" + path + "/oauth/client"
		for _, method := range []string{"GET", "POST", "DELETE"} {
			a.handle(mux, method, tool+"custom-client", "credential_manage", a.oauthClient(false, false))
			a.handle(mux, method, trigger, "plugin_preferences", a.oauthClient(true, false))
		}
		a.handle(mux, "GET", tool+"client-schema", "", a.oauthClient(false, true))
	}
}

func oauthProvider(raw string, trigger bool) (domain.OAuthProvider, error) {
	parse := domain.ToolID
	if trigger {
		parse = domain.ParseID
	}
	id, err := parse(raw)
	return domain.OAuthProvider{ID: id, Trigger: trigger}, err
}

func (a API) oauthClient(trigger, schema bool) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		ctx := r.Context()
		provider := pathProvider(r)
		key, err := oauthProvider(provider, trigger)
		if err != nil {
			return err
		}
		switch r.Method {
		case http.MethodGet:
			out, err := a.Service.OAuthSettings(ctx, sc, key, provider, !trigger && !schema)
			if err != nil {
				return err
			}
			httpserver.WriteJSON(w, 200, out)
			return nil
		case http.MethodPost:
			var body struct {
				Params  domain.Credentials `json:"client_params"`
				Enabled *bool              `json:"enabled"`
				Custom  *bool              `json:"enable_oauth_custom_client"`
			}
			if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
				return nil
			}
			enabled := body.Custom
			if trigger {
				enabled = body.Enabled
			}
			err = a.Service.SetOAuthClient(ctx, sc, key, body.Params, enabled)
		case http.MethodDelete:
			err = a.Service.Store.DeleteOAuthClient(ctx, sc, key)
		}
		if err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, object{"result": "success"})
		return nil
	}
}
