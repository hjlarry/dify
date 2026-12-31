package provider_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestTrialModelCatalog(t *testing.T) {
	for _, k := range strings.Fields("OPENAI ANTHROPIC GEMINI XAI DEEPSEEK TONGYI AZURE_OPENAI") {
		prefix := "HOSTED_" + k + "_"
		t.Setenv(prefix+"API_KEY", "")
		t.Setenv(prefix+"PAID_ENABLED", fmt.Sprint(k == "ANTHROPIC" || k == "XAI" || k == "GEMINI" || k == "AZURE_OPENAI"))
		t.Setenv(prefix+"TRIAL_ENABLED", fmt.Sprint(k != "ANTHROPIC" && k != "XAI"))
	}
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		t.Error("unexpected daemon request", call.Path)
	})
	c := serve(t, d)
	const path = "/console/api/trial-models"
	c.Do("GET", path, "", nil, 401)
	c.Login()
	var plan atomic.Value
	plan.Store("unexpected")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/v1/subscription/info" || q.Get("tenant_id") != c.Tenant || q.Get("exclude_vector_space") != "true" {
			t.Error("unexpected billing request", r.URL)
		}
		selected := plan.Load().(string)
		switch selected {
		case "unexpected":
			t.Error("unexpected subscription lookup")
		case "outage":
			http.Error(w, "redacted", http.StatusServiceUnavailable)
		case "malformed":
			_, _ = fmt.Fprint(w, `{"subscription":{}}`)
		case "denied":
			http.Error(w, "redacted", http.StatusForbidden)
		default:
			_, _ = fmt.Fprintf(w, `{"enabled":true,"subscription":{"plan":%q},"members":{"size":0,"limit":10},"apps":{"size":1,"limit":5},"knowledge_rate_limit":{"size":0,"limit":100},"documents_upload_quota":{"size":"0","limit":"10"},"next_credit_reset_date":"100","workflow_max_tree_depth":"8"}`, selected)
		}
	}))
	defer srv.Close()
	port, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL + "/v1", BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	community := c.Auth.SaaS
	c.Auth.SaaS = port
	check := func(p string, expected ...any) {
		t.Helper()
		plan.Store(p)
		result := c.JSON("GET", "trial-models?tenant_id=other", nil, 200)
		if expected == nil {
			expected = []any{}
		}
		if !reflect.DeepEqual(result["trial_models"], expected) {
			t.Fatal(p, result)
		}
	}
	const open = "langgenius/openai/openai"
	const claude = "langgenius/anthropic/anthropic"
	const gemini = "langgenius/gemini/google"
	const x = "langgenius/x/x"
	const deep = "langgenius/deepseek/deepseek"
	const tongyi = "langgenius/tongyi/tongyi"
	check("unexpected", open, claude, gemini, x, deep, tongyi)
	c.Auth.SaaS = community
	c.Auth.Config.Edition = "CLOUD"
	c.SignIn()
	c.Auth.SaaS = port
	check("sandbox", open, gemini, deep, tongyi)
	check("professional", claude, gemini, x)
	check("team", claude, gemini, x)
	check("outage")
	for _, p := range []string{"malformed", "denied"} {
		plan.Store(p)
		c.Do("GET", path, "", nil, 503)
	}
}
