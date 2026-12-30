package acceptance_test

import (
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type exclusion struct {
	ID          string   `yaml:"id"`
	Routes      []string `yaml:"forbidden_routes"`
	Identifiers []string `yaml:"forbidden_identifiers"`
}

func exclusions(t *testing.T) []exclusion {
	data, err := os.ReadFile("../../spec/FORBIDDEN_SCOPE.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Removed  []exclusion `yaml:"confirmed_kill"`
		Deferred []exclusion `yaml:"phase1_skip_unreleased"`
	}
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	return append(spec.Removed, spec.Deferred...)
}

// Paths in the locked policy are examples. Some features have further
// aliases, including methods sharing a URL with a retained feature.
func excluded(r [4]string, rules []exclusion) string {
	method, path, handler := r[0], r[1], r[2]
	for _, rule := range rules {
		for _, part := range rule.Routes {
			if strings.HasPrefix(path+"/", part+"/") || !strings.HasPrefix(part, "/api/") && strings.Contains(path+"/", part+"/") {
				return rule.ID
			}
		}
	}
	switch {
	case strings.Contains(handler, ".agent.external"):
		return "external_agents"
	case strings.Contains(handler, ".workflow_human_input_v2."):
		return "human_input_v2"
	case strings.Contains(handler, ".file_scan."):
		return "file_scan"
	case strings.Contains(handler, ".app.annotation."):
		return "annotation_reply"
	case strings.HasPrefix(path, "/api/conversations/") && (strings.HasSuffix(path, "/pin") || strings.HasSuffix(path, "/unpin")):
		return "installed_apps_and_trial_apps"
	case strings.Contains(handler, ".rag_pipeline.rag_pipeline"), strings.HasSuffix(path, "/pipeline-execution-log"):
		return "rag_pipeline_appmode"
	case strings.Contains(handler, ".workspace.load_balancing_config."):
		return "long_tail_ops_sdks_and_load_balancing"
	case handler == "controllers.console.app.workflow.WorkflowOnlineUsersApi":
		return "workflow_collaboration_and_comments"
	case strings.Contains(handler, ".console.evaluation."), handler == "controllers.console.app.workflow.WorkflowKindConvertApi":
		return "evaluation_module"
	// AverageResponseTimeStatistic admits only the retired Completion mode.
	case handler == "controllers.console.app.statistic.AverageResponseTimeStatistic",
		strings.Contains(handler, ".workspace.snippets."), strings.Contains(path, "/completion-conversations"), strings.HasSuffix(path, "/completion"), strings.HasSuffix(path, "/completion:run"):
		return "dead_app_modes_and_snippets"
	case strings.Contains(handler, ".app.audio."):
		return "app_level_audio_toggles"
	case method == "GET" && path == "/console/api/login", method == "POST" && path == "/api/passport",
		strings.HasPrefix(handler, "controllers.web.account"), strings.HasPrefix(handler, "controllers.web.login."),
		strings.HasPrefix(handler, "controllers.web.forgot_password."), strings.HasPrefix(handler, "controllers.web.me."),
		strings.HasPrefix(handler, "controllers.web.migration."):
		return "webapp_standalone_auth"
	}
	return ""
}

var tokenPattern = regexp.MustCompile("<[^>]+>")

func sampleRoute(pattern string) string {
	return tokenPattern.ReplaceAllStringFunc(pattern, func(param string) string {
		switch {
		case param == "<path:credential_type>":
			return "api-key"
		case strings.HasPrefix(param, "<int:"):
			return "1"
		case strings.HasPrefix(param, "<path:provider") || param == "<path:plugin_id>":
			return "langgenius/demo/demo"
		default:
			return "c848d54a-cbe7-418e-af74-a831a965d7b2"
		}
	})
}

// Probe retained routes without authentication. For removed console features,
// use a signed-in owner to get past any common wildcard login check. A
// Dify-specific not_found can be a valid reply to a nonexistent resource.
// Reject the Go mux fallback separately, including from nested routers.
func probe(t *testing.T, c *http.Client, base string, r [4]string) bool {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), r[0], base+sampleRoute(r[1]), strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Jar != nil {
		for _, cookie := range c.Jar.Cookies(req.URL) {
			if cookie.Name == "csrf_token" {
				req.Header.Set("X-CSRF-Token", cookie.Value)
			}
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode >= 500 {
		t.Errorf("%s %s returned %d", r[0], r[1], resp.StatusCode)
	}
	if c.Jar != nil {
		return resp.StatusCode != 404 && resp.StatusCode != 405
	}
	return !(resp.StatusCode == 404 && string(data) == "404 page not found\n" || resp.StatusCode == 405 && string(data) == "Method Not Allowed\n")
}

func TestReferenceAdmissions(t *testing.T) {
	rules := exclusions(t)
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.env = append(d.env, "ENABLE_COLLABORATION_MODE=true", "ENABLE_EVALUATION=true", "FILE_SCAN_ENABLED=true")
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.start("api")
	d.Login()
	features := d.JSON("GET", "features", nil, 200)
	for _, key := range []string{"workflow_collaboration_enabled", "workflow_collaboration_upgrade_available", "evaluation_enabled", "evaluation_upgrade_available", "enable_file_scan"} {
		if features[key] != false {
			t.Errorf("retired feature %s = %v, want false", key, features[key])
		}
	}
	owner := *d.Client
	owner.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := owner
	c.Jar = nil

	var missing []string
	matched, removed := 0, 0
	for _, r := range inventory(t, "routes") {
		key := r[0] + "\t" + r[1]
		if rule := excluded(r, rules); rule != "" {
			client := &c
			if strings.HasPrefix(r[1], "/console/api/") {
				client = &owner
			}
			if probe(t, client, d.URL, r) {
				t.Errorf("%s (%s) is reachable", key, rule)
			}
			removed++
		} else if probe(t, &c, d.URL, r) {
			matched++
		} else {
			missing = append(missing, key)
		}
	}
	t.Logf("%d excluded, %d handled, %d unrouted", removed, matched, len(missing))
	previous, err := os.ReadFile("testdata/surface/unrouted.tsv")
	if err != nil {
		t.Fatal(err)
	}
	var known []string
	if len(previous) > 0 {
		known = strings.Split(strings.TrimSuffix(string(previous), "\n"), "\n")
	}
	if !slices.IsSorted(known) {
		t.Fatal("unrouted list out of order")
	}
	for _, change := range []struct {
		list, other []string
		kind        string
	}{{missing, known, "lost admission"}, {known, missing, "review newly matched route and remove from unrouted.tsv"}} {
		for _, key := range change.list {
			if _, found := slices.BinarySearch(change.other, key); !found {
				t.Errorf("%s: %s", change.kind, key)
			}
		}
	}
}
