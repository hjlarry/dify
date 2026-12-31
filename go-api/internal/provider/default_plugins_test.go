package provider_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestDefaultPlugins(t *testing.T) {
	const first = "langgenius/demo:1.0.0@0123456789abcdef0123456789abcdef"
	const second = "acme/tool:1.0.0@0123456789abcdef0123456789abcdef"
	for _, tc := range []string{"async", "all", "missing", "failed", "lost", "timeout", "foreign", "invalid-model"} {
		t.Run(tc, func(t *testing.T) {
			task := uuid.NewString()
			var installs, lookups, polls atomic.Int32
			market := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/api/v1/plugins/batch" || r.Header.Get("X-Dify-Version") != "1.21.1" {
					t.Error("unexpected catalog request", r.URL.Path)
				}
				lookups.Add(1)
				var input struct {
					IDs []string `json:"plugin_ids"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil || !slices.Equal(input.IDs, []string{"langgenius/demo", "missing/plugin", "acme/tool"}) {
					t.Error(input, err)
				}
				plugins := []obj{}
				if tc != "missing" {
					plugins = []obj{
						{"plugin_id": "acme/tool", "latest_version": "1.0.0", "latest_package_identifier": second, "status": "active"},
						{"plugin_id": "langgenius/demo", "latest_version": "1.0.0", "latest_package_identifier": first, "status": "active"},
					}
				}
				_ = json.NewEncoder(w).Encode(obj{"data": obj{"plugins": plugins}})
			}))
			defer market.Close()
			d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
				switch c.Path {
				case "management/fetch/manifest":
					mock.Reply(w, obj{"name": "demo"})
				case "management/decode/from_identifier":
					mock.Reply(w, obj{"unique_identifier": c.Query.Get("plugin_unique_identifier"), "manifest": obj{"name": "demo"}, "verification": obj{"authorized_category": "langgenius"}})
				case "management/install/identifiers":
					installs.Add(1)
					ids, _ := c.Body["plugin_unique_identifiers"].([]any)
					if len(ids) != 2 || ids[0] != first || ids[1] != second || c.Body["source"] != "marketplace" {
						t.Error(c.Body)
					}
					switch tc {
					case "all", "invalid-model":
						mock.Reply(w, obj{"all_installed": true, "task_id": ""})
					case "lost":
						http.Error(w, "reply unavailable", http.StatusServiceUnavailable)
					default:
						mock.Reply(w, obj{"all_installed": false, "task_id": task})
					}
				case "management/install/tasks":
					if tc != "lost" {
						t.Error("unexpected recovery")
					}
					queued := func(id, tenant, source, other string) obj {
						return obj{"id": id, "tenant_id": tenant, "status": "running", "plugins": []obj{{"plugin_unique_identifier": other, "source": source}, {"plugin_unique_identifier": first, "source": source}}}
					}
					mock.Reply(w, []obj{queued(uuid.NewString(), uuid.NewString(), "marketplace", second), queued(uuid.NewString(), c.Tenant, "github", second), queued(uuid.NewString(), c.Tenant, "marketplace", first), queued(task, c.Tenant, "marketplace", second)})
				case "management/install/tasks/" + task:
					status := "success"
					n := polls.Add(1)
					if n == 1 || tc == "timeout" {
						status = "pending"
					} else if n == 2 {
						status = "running"
					} else if tc == "failed" {
						status = "failed"
					}
					id := task
					if tc == "foreign" {
						id = uuid.NewString()
					}
					mock.Reply(w, obj{"id": id, "tenant_id": c.Tenant, "status": status})
				default:
					t.Error("unexpected daemon call", c.Path)
					http.NotFound(w, r)
				}
			})
			var service *usecase.Service
			c := serveConfigured(t, d, func(s *usecase.Service) {
				service = s
				s.Packages = adapter.Packages{HTTP: market.Client(), MarketplaceURL: market.URL}
			})
			c.Login()
			c.Auth.Config.DefaultModels = "llm:acme/chat/text:chat:latest, text-embedding:acme/embed/vector:small"
			if tc == "invalid-model" {
				c.Auth.Config.DefaultModels += ",invalid:acme/model/example:unknown"
			}
			ctx, db := t.Context(), c.Storage.PG
			pgtest.Exec(t, db, `INSERT INTO go_plugin_defaults(tenant_id,plugin_ids) VALUES($1,ARRAY['langgenius/demo','missing/plugin','acme/tool'])`, c.Tenant)
			step := func(claimed, failed bool) {
				t.Helper()
				got, err := service.ProcessPluginDefaults(ctx)
				if got != claimed || (err != nil) != failed {
					t.Fatal(got, err, tc, installs.Load(), polls.Load())
				}
			}
			release := func() {
				pgtest.Exec(t, db, "UPDATE go_plugin_defaults SET available_at=now() WHERE tenant_id=$1", c.Tenant)
			}
			count := func(want int, query string) {
				t.Helper()
				var n int
				if err := db.QueryRow(ctx, query, c.Tenant).Scan(&n); err != nil || n != want {
					t.Fatal(n, want, query, err)
				}
			}
			c.Auth.Config.Marketplace = false
			step(false, false)
			c.Auth.Config.Marketplace = true
			step(true, tc == "lost" || tc == "invalid-model")
			if tc == "lost" {
				release()
				step(true, false)
			}
			if tc != "all" && tc != "missing" && tc != "invalid-model" {
				count(0, "SELECT count(*) FROM tenant_default_models WHERE tenant_id=$1")
				step(false, false)
				if tc == "timeout" {
					pgtest.Exec(t, db, "UPDATE go_plugin_defaults SET attempt=60 WHERE tenant_id=$1", c.Tenant)
				}
				release()
				step(true, tc == "foreign" || tc == "timeout")
				if tc != "foreign" && tc != "timeout" {
					release()
					step(true, false)
					release()
					step(true, tc == "failed")
				}
			}
			wantCalls, wantModels, wantFailed := 1, 2, 0
			if tc == "missing" {
				wantCalls = 0
				wantModels = 0
			}
			if tc == "foreign" || tc == "timeout" {
				wantModels = 0
			}
			if tc == "failed" || tc == "foreign" || tc == "timeout" || tc == "invalid-model" {
				wantFailed = 1
			}
			if lookups.Load() != 1 || int(installs.Load()) != wantCalls {
				t.Fatal("repeated installation", lookups.Load(), installs.Load())
			}
			count(wantModels, "SELECT count(*) FROM tenant_default_models WHERE tenant_id=$1 AND model_name IN ('chat:latest','small')")
			count(wantFailed, "SELECT count(*) FROM go_plugin_defaults WHERE tenant_id=$1 AND failed_at IS NOT NULL AND failure IS NOT NULL AND lease IS NULL")
			release()
			step(false, false)
		})
	}
}
