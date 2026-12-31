package httpclient_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestConfiguredAgentsFailClosed(t *testing.T) {
	for _, body := range []string{`{}`, `null`, `{"configured_agent_ids":null}`, `{"configured_agent_ids":["foreign"]}`, `{"configured_agent_ids":["a","a"]}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.Header.Get("X-Inner-Tenant-Id") != "t" || r.Header.Get("X-Inner-Account-Id") != "" {
				t.Error(r.Method)
			}
			_, _ = fmt.Fprint(w, body)
		}))
		_, p, err := httpclient.New(config.Config{Edition: "COMMUNITY", RBACEnabled: true, EnterpriseRBACAPIURL: srv.URL, EnterpriseAPISecret: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.ConfiguredAgents(t.Context(), "t", []string{"a", "b"}); err == nil {
			t.Errorf("accepted %s", body)
		}
		if _, err := p.MigrateAgentRoles(t.Context(), "t", false); err == nil {
			t.Errorf("accepted empty report %s", body)
		}
		srv.Close()
	}
}
