package provider_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

type checkoutPermission struct {
	commercial.CommunityPorts
	scene string
}

func (p checkoutPermission) CheckAccess(_ context.Context, _, _, scene, kind, id string) (bool, error) {
	return p.scene == scene && kind == "" && id == "", nil
}

func TestModelProviderCheckout(t *testing.T) {
	c := serve(t, mock.New(t, func(w http.ResponseWriter, r *http.Request, _ mock.Call) {
		t.Error("unexpected daemon request")
		http.NotFound(w, r)
	}))
	c.Login()
	const base = ws + "model-providers/"
	const path = base + "anthropic/checkout-url"
	c.JSON("GET", path, nil, 503)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/v1/model-provider/payment-link" || r.Header.Get("Billing-Api-Secret-Key") != "local" || len(q) != 4 || q.Get("provider_name") != "anthropic" || q.Get("account_id") != c.Account || q.Get("tenant_id") != c.Tenant || q.Get("prefilled_email") != "demo@example.test" {
			t.Error(r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"url":"https://billing.example.test/pay"}`)
	}))
	defer server.Close()
	port, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: server.URL + "/v1", BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	c.Auth.SaaS = port
	for _, name := range []string{"openai", "org/plugin/anthropic"} {
		r := c.JSON("GET", base+name+"/checkout-url", nil, 400)
		if r["code"] != "invalid_param" || r["message"] != "provider name "+name+" is invalid" {
			t.Fatal(r)
		}
	}
	if r := c.JSON("GET", path+"?account_id=fake&tenant_id=other&prefilled_email=x", nil, 200); len(r) != 1 || r["payment_link"] != "https://billing.example.test/pay" {
		t.Fatal(r)
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", c.Account)
	c.JSON("GET", path, nil, 403)
	c.Auth.Config.RBACEnabled = true
	c.Auth.Enterprise = checkoutPermission{scene: "plugin_model_config"}
	c.JSON("GET", path, nil, 403)
	c.Auth.Enterprise = checkoutPermission{scene: "billing_manage"}
	c.JSON("GET", path, nil, 200)
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
