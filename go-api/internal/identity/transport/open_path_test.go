package transport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenPathSuffixes(t *testing.T) {
	mux := http.NewServeMux()
	paths := openPaths{}
	const base = "/workspaces/{workspace_id}/model-providers/{provider}"
	for _, op := range []struct{ method, path, label string }{
		{"GET", base, "detail"},
		{"GET", base + "/models/settings", "settings"},
		{"POST", base + "/credentials", "create"},
		{"POST", base + "/models/credentials", "model"},
		{"POST", base + "/credentials/{credential_id}:activate", "activate"},
		{"POST", base + "/models/credentials/{credential_id}:activate", "activate-model"},
		{"DELETE", "/workspaces/{workspace_id}/plugins/{plugin_id}", "delete"},
	} {
		if !paths.add(openOperation{Method: op.method, Path: op.path}, func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, op.label, " ", r.PathValue("workspace_id"), "/", r.PathValue("provider"), r.PathValue("plugin_id"), "/", r.PathValue("credential_id"))
		}) {
			t.Fatal(op)
		}
	}
	paths.register(mux)
	for _, tt := range []struct{ method, path, want string }{
		{"GET", "model-providers/acme/demo/model/credentials", ""},
		{"GET", "model-providers/acme/demo/model/models/extra", ""},
		{"GET", "model-providers/acme/demo/model", "detail ws/acme/demo/model/"},
		{"GET", "model-providers/demo/models/settings", "settings ws/demo/"},
		{"GET", "model-providers/acme%2Fdemo%2Fmodel/models/settings", "settings ws/acme/demo/model/"},
		{"POST", "model-providers/acme/demo/model/credentials", "create ws/acme/demo/model/"},
		{"POST", "model-providers/acme/demo/model/models/credentials", "model ws/acme/demo/model/"},
		{"POST", "model-providers/demo/credentials/id:activate", "activate ws/demo/id"},
		{"POST", "model-providers/acme/demo/model/models/credentials/id:activate", "activate-model ws/acme/demo/model/id"},
		{"POST", "model-providers/acme/demo/model/credentials/id:other", ""},
		{"POST", "model-providers/acme/demo/model/credentials/:activate", ""},
		{"DELETE", "plugins/acme/demo", "delete ws/acme/demo/"},
	} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(tt.method, "/workspaces/ws/"+tt.path, nil))
		if tt.want == "" && rr.Code != 404 || tt.want != "" && (rr.Code != 200 || rr.Body.String() != tt.want) {
			t.Fatal(tt, rr.Code, rr.Body.String())
		}
	}
}
