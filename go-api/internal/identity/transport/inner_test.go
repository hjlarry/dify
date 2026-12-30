package transport_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/transport"
)

func TestAdministrativeInnerAPI(t *testing.T) {
	f := fixture(t)
	c := transport.Console{Auth: f.auth}
	guard := c.Inner(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	check := func(status int, reason string, keys ...string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/inner/api/enterprise/workspace", nil)
		for _, k := range keys {
			r.Header.Add("X-Inner-Api-Key", k)
		}
		w := httptest.NewRecorder()
		guard(w, r)
		if w.Code != status || reason != "" && payload(w)["code"] != reason {
			t.Fatalf("wanted %d %s got %d %s", status, reason, w.Code, w.Body)
		}
	}
	cfg := &f.auth.Config
	cfg.InitPassword = "init"
	check(401, "not_init_validated")
	cfg.InitPassword = ""
	check(401, "not_setup")
	cfg.Edition = "CLOUD"
	cfg.PluginInnerKey = "plugin"
	check(404, "not_found")
	cfg.InnerAPI = true
	check(401, "inner_api_unauthorized", "")
	cfg.InnerAPIKey = "admin"
	check(401, "inner_api_unauthorized")
	check(401, "inner_api_unauthorized", "plugin")
	check(401, "inner_api_unauthorized", "admin", "admin")
	check(204, "", "admin")
	cfg.Edition = "COMMUNITY"
	f.setup()
	check(204, "", "admin")
}
