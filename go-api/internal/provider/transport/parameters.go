package transport

import (
	"errors"
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) dynamicOptions(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var in domain.DynamicParameter
	var missing []string
	if r.Method == "GET" {
		q := r.URL.Query()
		in = domain.DynamicParameter{Plugin: q.Get("plugin_id"), Provider: q.Get("provider"), Action: q.Get("action"), Parameter: q.Get("parameter"), Kind: q.Get("provider_type"), Credential: q.Get("credential_id")}
	} else {
		if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
			return nil
		}
		in.Kind = "trigger"
		if in.Values == nil {
			missing = append(missing, "credentials")
		}
		if in.Credential == "" {
			missing = append(missing, "credential_id")
		}
	}
	for _, field := range []struct{ name, value string }{{"plugin_id", in.Plugin}, {"provider", in.Provider}, {"action", in.Action}, {"parameter", in.Parameter}, {"provider_type", in.Kind}} {
		if field.value == "" {
			missing = append(missing, field.name)
		}
	}
	if len(missing) > 0 {
		httpserver.MissingFields(w, missing...)
		return nil
	}
	if in.Kind != "tool" && in.Kind != "trigger" {
		return identity.Reject(422, "unprocessable_entity", "Invalid provider_type")
	}
	options, err := a.Service.DynamicOptions(r.Context(), sc, in)
	var public *domain.ParameterError
	var plugin *domain.PluginError
	switch {
	case errors.As(err, &public):
		return identity.Reject(400, "plugin_error", public.Message)
	case errors.As(err, &plugin):
		if plugin.Code == -500 || plugin.Status >= 500 {
			return identity.Reject(500, "internal_server_error", "Internal Server Error")
		}
		return identity.Reject(400, "plugin_error", "Plugin daemon rejected the parameter request.")
	}
	return pluginReply(w, "options", options, err)
}
