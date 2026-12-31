package acceptance_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// Compare the entire served catalog with the definitions checked against
// 1.21.1 by reference/inventory.py. A dropped registration used to disappear
// silently when the API filtered the catalog to registered operations.
func (d *deployment) checkCatalog(edition string) {
	t := d.T
	t.Helper()
	version := d.json("", "GET", openPrefix+"/_version", nil, 200)
	if version["version"] != "1.21.1" || version["edition"] != edition {
		t.Fatal(version)
	}
	raw, err := os.ReadFile("../identity/transport/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var expected struct{ Ops map[string]object }
	if err = json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	catalog := d.json("", "GET", openPrefix+"/_catalog", nil, 200)
	actual := catalog["ops"].(object)
	if len(expected.Ops) != 154 || len(actual) != len(expected.Ops) {
		t.Error("unexpected catalog size", len(actual), len(expected.Ops))
	}
	for name, want := range expected.Ops {
		if !reflect.DeepEqual(actual[name], want) {
			t.Errorf("lost or changed operation %s", name)
		}
	}
}

func (d *deployment) editionServices(t *testing.T, edition string) {
	t.Helper()
	d.env = append(d.env, "DEPLOYMENT_EDITION="+edition)
	switch edition {
	case "CLOUD":
		d.env = append(d.env, "BILLING_API_URL="+new(quotaServer).endpoint(t, d.Tenant), "BILLING_API_SECRET_KEY=test-billing")
	case "ENTERPRISE":
		ee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Enterprise-Api-Secret-Key") != "test-ee" || r.Method != "GET" {
				t.Error("unexpected enterprise authorization")
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/inner/api/info":
				_, _ = fmt.Fprint(w, `{"License":{"status":"active"},"EnableEmailPasswordLogin":true}`)
			case "/inner/api/workspace/" + d.Tenant + "/info":
				_, _ = fmt.Fprint(w, `{"WorkspaceMembers":{"enabled":true,"used":1,"limit":10}}`)
			default:
				t.Error("unexpected enterprise request", r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(ee.Close)
		d.env = append(d.env, "ENTERPRISE_API_URL="+ee.URL, "ENTERPRISE_API_SECRET_KEY=test-ee")
	}
}

func TestRetainedSurfaceCoverage(t *testing.T) {
	rules := exclusions(t)
	routes := inventory(t, "routes")
	for _, edition := range []string{"COMMUNITY", "CLOUD", "ENTERPRISE"} {
		t.Run(edition, func(t *testing.T) {
			d := isolated(t, pgtest.Open(t), modelDaemon(t))
			stop := d.start("api")
			d.Login()
			app, _ := d.publish(graphLLM)
			_, personal := d.personal(app)
			stop()
			d.editionServices(t, edition)
			d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
			d.start("api")
			d.checkCatalog(edition)
			if got := d.json(personal, "GET", openPrefix+"/apps", nil, 200); got["total"] != float64(1) || got["data"].([]any)[0].(object)["id"] != app {
				t.Fatal("existing application inaccessible")
			}
			c := *d.Client
			c.Jar = nil
			c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			count := 0
			for _, row := range routes {
				if excluded(row, rules) != "" {
					continue
				}
				if !probe(t, &c, d.URL, row) {
					t.Errorf("lost admission for %s %s", row[0], row[1])
				}
				count++
			}
			if count != 1359 {
				t.Fatal("review changed route count", count)
			}
			t.Logf("%d retained method/path pairs, 154 catalog operations", count)
			if edition == "COMMUNITY" {
				for _, command := range inventory(t, "commands") {
					if command[2] == "commands.plugin.install_rag_pipeline_plugins" {
						continue
					}
					args := append(strings.Fields(command[0]), "--help")
					if d.operatorCommand(true, "", args...) == "" {
						t.Error("worker failed to describe", command[0])
					}
				}
			}
		})
	}
}
