package provider_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestModelProviderCredits(t *testing.T) {
	c := serve(t, mock.New(t, func(w http.ResponseWriter, r *http.Request, _ mock.Call) { t.Error("unexpected plugin call") }))
	const endpoint = ws + "model-providers/credits"
	c.Do("GET", "/console/api/"+endpoint, "", nil, 401)
	c.Login()
	unknown := obj{"pool_type": nil, "quota_limit": nil, "quota_used": nil, "remaining_credits": nil, "is_unlimited": false, "is_exhausted": true, "exhausted_at": nil, "next_credit_reset_date": nil}
	if got := c.JSON("GET", endpoint, nil, 200); !reflect.DeepEqual(got, unknown) {
		t.Fatal(got)
	}
	var state atomic.Value
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Billing-Api-Secret-Key") != "local" {
			t.Error("invalid billing operation")
		}
		opt := state.Load().(string)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/account/in-freeze" {
			_, _ = fmt.Fprint(w, `{"data":false,"freezeType":""}`)
			return
		}
		if r.URL.Query().Get("tenant_id") != c.Tenant {
			t.Error("untrusted tenant")
		}
		switch r.URL.Path {
		case "/v1/subscription/info":
			if r.URL.Query().Get("exclude_vector_space") != "true" {
				t.Error("unexpected full subscription")
			}
			if opt == "no-sub" {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			plan := "team"
			if opt == "trial" {
				plan = "sandbox"
			}
			_, _ = fmt.Fprintf(w, `{"enabled":true,"subscription":{"plan":%q},"members":{"size":1,"limit":10},"apps":{"size":0,"limit":10},"knowledge_rate_limit":{"size":0,"limit":100},"documents_upload_quota":{"size":0,"limit":10},"next_credit_reset_date":"0","workflow_max_tree_depth":"8"}`, plan)
		case "/v1/quota/balance":
			reads.Add(1)
			bucket := "paid"
			if opt == "trial" {
				bucket = "trial"
			}
			if r.URL.Query().Get("feature_key") != "credit_pool" || r.URL.Query().Get("bucket") != bucket || opt == "no-sub" {
				t.Error("wrong credit pool")
			}
			quota, usage := 10, 2
			switch opt {
			case "no-balance":
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			case "malformed":
				_, _ = fmt.Fprint(w, `{"quota":"0"}`)
				return
			case "unlimited":
				quota = -1
			case "exhausted":
				usage = 11
			case "zero":
				quota = 0
			}
			_, _ = fmt.Fprintf(w, `{"quota":"%d","usage":"%d","available":"2","reserved":"6","exhausted_at":"44"}`, quota, usage)
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL, BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	c.Auth.Config.Edition = "CLOUD"
	c.SignIn()
	c.Auth.Config.BillingEnabled = true
	c.Auth.SaaS = port
	for _, tt := range []struct {
		name                                 string
		limit, usage, remaining, exhaustedAt any
		unlimited, exhausted                 bool
	}{
		{"no-sub", nil, nil, nil, nil, false, true},
		{"no-balance", nil, nil, nil, nil, false, true},
		{"unlimited", float64(-1), float64(2), float64(-1), nil, true, false},
		{"exhausted", float64(10), float64(11), float64(0), float64(44), false, true},
		{"trial", float64(10), float64(2), float64(8), nil, false, false},
		{"zero", float64(0), float64(2), float64(0), nil, false, true},
	} {
		state.Store(tt.name)
		var pool, plan, reset any = "paid", "team", float64(0)
		if tt.name == "trial" {
			pool, plan = "trial", "sandbox"
		}
		if tt.name == "no-sub" {
			pool, plan, reset = nil, nil, nil
		}
		expected := obj{"pool_type": pool, "quota_limit": tt.limit, "quota_used": tt.usage, "remaining_credits": tt.remaining, "is_unlimited": tt.unlimited, "is_exhausted": tt.exhausted, "exhausted_at": tt.exhaustedAt, "next_credit_reset_date": reset}
		got := c.JSON("GET", endpoint+"?tenant_id=other", nil, 200)
		if !reflect.DeepEqual(got, expected) {
			t.Fatal(tt.name, got)
		}
		summary := c.JSON("GET", ws+"summary", nil, 200)
		if summary["plan"] != plan || summary["credits"] != tt.remaining {
			t.Fatal(tt.name, summary)
		}
		if plan != nil {
			data := c.JSON("POST", "workspaces/switch", obj{"tenant_id": c.Tenant}, 200)["new_tenant"].(obj)
			if data["trial_credits_exhausted_at"] != tt.exhaustedAt || data["trial_credits"] != tt.limit || data["trial_credits_used"] != tt.usage {
				t.Fatal(tt.name, data)
			}
		}
	}
	if reads.Load() != 15 {
		t.Fatal(reads.Load())
	}
	state.Store("malformed")
	c.JSON("GET", endpoint, nil, 503)
}
