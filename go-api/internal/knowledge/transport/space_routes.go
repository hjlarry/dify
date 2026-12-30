package transport

import (
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const spaceRoot = "/console/api/knowledge-fs"

func (a API) RegisterSpaces(mux *http.ServeMux, agentShell bool) {
	// The product may be off even when a base URL and keys are configured.
	// Availability follows the validated gateway and the deployment edition.
	enabled := a.Service.Spaces != nil
	a.registerSpaceAdmin(mux)
	a.registerSourceReads(mux)
	a.registerSourceActions(mux)
	a.registerSourcePreviews(mux)
	a.registerSpaceDeletions(mux)
	a.registerSpaceTasks(mux)
	a.registerSpaceDocuments(mux)
	a.registerSpaceUploads(mux)
	a.registerQuality(mux)
	a.registerResearch(mux)
	a.registerStreams(mux)
	a.registerSpaceOverview(mux)
	a.registerTidy(mux)
	a.registerSpaceSettings(mux)
	mux.HandleFunc("GET "+spaceRoot+"/features", a.Required(func(w http.ResponseWriter, r *http.Request) {
		httpserver.WriteJSON(w, 200, object{"upload_enabled": enabled, "agent_enabled": enabled && agentShell})
	}))
	if !enabled {
		mux.HandleFunc("GET "+spaceRoot+"/.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
			httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
		})
	}
}

func (a API) RegisterSpaceCallbacks(mux *http.ServeMux, key string) {
	const root = "/inner/api/knowledge-fs/"
	mux.HandleFunc("POST "+root+"texts", httpserver.PluginInner(key, a.spaceIndex(true)))
	mux.HandleFunc("POST "+root+"vectors", httpserver.PluginInner(key, a.spaceIndex(false)))
	mux.HandleFunc("POST "+root+"tidb-binding", httpserver.PluginInner(key, a.spaceBinding))
	mux.HandleFunc("POST "+root+"background/jobs", httpserver.PluginInner(key, a.spacePublish))
	mux.HandleFunc("GET "+root+"background/health", httpserver.PluginInner(key, a.spacePublisherHealth))
	mux.HandleFunc("GET "+root+"remote-image", httpserver.PluginInner(key, a.remoteImage))
	mux.HandleFunc("GET "+root+"query-image", httpserver.PluginInner(key, a.queryImage))
	for _, op := range []string{"GET object", "GET object/metadata", "DELETE object", "PUT object", "GET objects", "GET health"} {
		method, path, _ := strings.Cut(op, " ")
		mux.HandleFunc(method+" "+root+"storage/"+path, httpserver.PluginInner(key, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if err := a.spaceStorage(w, r, path); err != nil {
				writeError(w, err)
			}
		}))
	}
}
