package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) pluginCallbacks(mux *http.ServeMux) {
	mux.HandleFunc("POST /inner/api/invoke/datasource", a.pluginCall(a.pluginDatasource))
	mux.HandleFunc("POST /inner/api/invoke/encrypt", a.pluginCall(a.pluginEncrypt))
	mux.HandleFunc("POST /inner/api/invoke/tool", a.pluginCall(a.pluginTool))
	mux.HandleFunc("POST /inner/api/download/file/request", httpserver.PluginInner(a.InnerKey, a.pluginDownloadRequest))
	mux.HandleFunc("POST /inner/api/upload/file/request", a.pluginCall(a.pluginUploadRequest))
	mux.HandleFunc("POST /inner/api/invoke/question-classifier", a.pluginCall(a.pluginNode("question-classifier")))
	mux.HandleFunc("POST /inner/api/invoke/parameter-extractor", a.pluginCall(a.pluginNode("parameter-extractor")))
	mux.HandleFunc("POST /inner/api/invoke/summary", a.pluginCall(a.pluginSummary))
	mux.HandleFunc("POST /inner/api/invoke/llm/structured-output", a.pluginCall(a.pluginStructured))
	mux.HandleFunc("POST /inner/api/invoke/llm", a.pluginCall(a.pluginLLM))
	mux.HandleFunc("POST /inner/api/invoke/moderation", a.pluginCall(a.pluginModerate))
	mux.HandleFunc("POST /inner/api/invoke/speech2text", a.pluginCall(a.pluginTranscribe))
	mux.HandleFunc("POST /inner/api/invoke/tts", a.pluginCall(a.pluginSpeech))
	mux.HandleFunc("POST /inner/api/invoke/rerank", a.pluginCall(a.pluginRerank))
	mux.HandleFunc("POST /inner/api/invoke/multimodal-embedding", a.pluginCall(a.pluginEmbedding))
	mux.HandleFunc("POST /inner/api/invoke/text-embedding", a.pluginCall(a.pluginEmbedding))
	mux.HandleFunc("POST /inner/api/invoke/model-catalog", a.pluginCall(a.pluginModels))
	mux.HandleFunc("POST /inner/api/fetch/app/info", a.pluginCall(a.pluginAppInfo))
	mux.HandleFunc("POST /inner/api/invoke/app", a.pluginCall(a.pluginApp))
}

func (a API) pluginCall(next func(http.ResponseWriter, *http.Request, domain.FileOwner, fields)) http.HandlerFunc {
	return httpserver.PluginInner(a.InnerKey, func(w http.ResponseWriter, r *http.Request) {
		var body fields
		limit := int64(64 << 20)
		if r.URL.Path == "/inner/api/invoke/speech2text" {
			limit = 4*provider.MaxAudioBytes + (1 << 20)
		}
		if !httpserver.DecodeJSON(w, r, &body, limit) {
			return
		}
		tenant, hasTenant := body["tenant_id"].(string)
		user, hasUser := body["user_id"].(string)
		if !hasTenant || !hasUser || tenant == "" {
			httpserver.WriteError(w, 400, "invalid_param", "tenant_id and user_id are required")
			return
		}
		caller, err := a.Service.ResolvePluginUser(r.Context(), tenant, user)
		if err != nil {
			pluginFailure(w, err)
			return
		}
		next(w, r, caller, body)
	})
}

func pluginFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrFileTenant), errors.Is(err, domain.ErrFileUser):
		httpserver.WriteError(w, 400, "invalid_param", err.Error())
	case errors.Is(err, identity.ErrAppMissing):
		httpserver.WriteError(w, 400, "invalid_param", "app not found")
	case errors.Is(err, identity.ErrAppBroken):
		httpserver.WriteError(w, 400, "invalid_param", "unexpected app type")
	default:
		httpserver.WriteError(w, 500, "internal_server_error", "Plugin invocation failed.")
	}
}

func (a API) pluginAppInfo(w http.ResponseWriter, r *http.Request, caller domain.FileOwner, body fields) {
	app, _ := body["app_id"].(string)
	data, err := a.Apps.PluginParameters(r.Context(), caller.Tenant, app)
	if err != nil {
		pluginFailure(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, fields{"data": fields{"data": data}, "error": ""})
}
