package acceptance_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestNetworkCleanupRestart(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	stop()
	path := "/v1/tenants/" + d.Tenant + "/apps/" + app + "/network-access-group-binding"
	var calls atomic.Int32
	network := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.Path != path || r.URL.RawQuery != "" || r.Header.Get("Billing-Api-Secret-Key") != "test-billing" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		_, _ = fmt.Fprint(w, `{"deleted":false}`)
	}))
	t.Cleanup(network.Close)
	billing := new(quotaServer)
	d.env = append(d.env, "DEPLOYMENT_EDITION=CLOUD", "BILLING_API_URL="+billing.endpoint(t, d.Tenant), "BILLING_API_SECRET_KEY=test-billing", "NETWORK_ACCESS_API_URL="+network.URL)
	stop = d.start("api")
	d.SignIn()
	d.JSON("DELETE", "apps/"+app, nil, 204)
	stop()
	check := func(q string) bool {
		t.Helper()
		var ok bool
		if err := db.QueryRow(ctx, q, app).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	due := func() {
		pgtest.Exec(t, db, `update go_network_binding_cleanups set available_at=now() where app_id=$1`, app)
	}
	if calls.Load() != 0 || !check(`select not exists(select 1 from apps where id=$1) and exists(select 1 from go_network_binding_cleanups where app_id=$1 and attempt=0 and available_at>now())`) {
		t.Fatal("policy job was not delayed after deletion")
	}
	due()
	stop = d.start("worker")
	d.await("policy cleanup retry without delaying local deletion", func() bool {
		return check(`select exists(select 1 from go_network_binding_cleanups where app_id=$1 and lease is null and attempt=1 and available_at>now())
   and not exists(select 1 from go_app_deletions where app_id=$1)`)
	})
	stop()
	due()
	d.start("worker")
	d.await("policy cleanup acknowledgement", func() bool {
		return check(`select not exists(select 1 from go_network_binding_cleanups where app_id=$1)`)
	})
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
