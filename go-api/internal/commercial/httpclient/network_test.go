package httpclient_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

const (
	networkTenant = "11111111-1111-4111-8111-111111111111"
	networkApp    = "22222222-2222-4222-8222-222222222222"
	networkActor  = "33333333-3333-4333-8333-333333333333"
	networkID     = "44444444-4444-4444-8444-444444444444"
)

func exerciseNetworkContract(t *testing.T, endpoint string) {
	t.Helper()
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("routed to billing", r.URL.Path)
		w.WriteHeader(404)
	}))
	defer billing.Close()
	p, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: billing.URL, NetworkAccessAPIURL: endpoint + "/v1/", BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	q := commercial.NetworkTarget{Tenant: networkTenant, Actor: networkActor}
	if list, err := p.NetworkGroups(ctx, q); err != nil || !list.Entitled || len(list.Groups) != 1 || list.Groups[0].ID != networkID {
		t.Fatal("list", err)
	}
	edit := commercial.NetworkGroupEdit{Name: "Office", CIDRs: []string{"192.0.2.0/24"}}
	if g, err := p.SaveNetworkGroup(ctx, q, edit); err != nil || g.ID != networkID {
		t.Fatal("create", err)
	}
	q.Group = networkID
	g, err := p.NetworkGroup(ctx, q)
	if err != nil || g.Version != 71 || g.Used != 1 || g.Enforcing != 1 || g.Name != "Office" || len(g.AppIDs) != 1 || g.AppIDs[0] != networkApp {
		t.Fatal("read", err, g)
	}
	edit.Version = g.Version
	if _, err = p.SaveNetworkGroup(ctx, q, edit); err != nil {
		t.Fatal("update", err)
	}
	if deleted, err := p.DeleteNetworkGroup(ctx, q, 71); err != nil || !deleted {
		t.Fatal("delete", err)
	}
	q.Group, q.App = "", networkApp
	policy, err := p.NetworkBinding(ctx, q)
	if err != nil || !policy.Entitled || !policy.Effective || policy.Binding == nil || policy.Binding.Group == nil || *policy.Binding.Group != networkID || policy.Binding.Version != 31 {
		t.Fatal("binding", err)
	}
	if status, err := p.NetworkStatus(ctx, q); err != nil || !status.Enabled || !status.Configured || !status.Entitled || len(status.Points) != 1 || status.Points[0] != "webapp" {
		t.Fatal("status", err)
	}
	update := commercial.NetworkBindingEdit{Enabled: true, Group: &g.ID, Points: []string{"webapp"}, Version: 31}
	if v, err := p.UpdateNetworkBinding(ctx, q, update); err != nil || !v.Effective || v.Binding == nil || !v.Binding.Enabled {
		t.Fatal("bind", err)
	}
	if deleted, err := p.CleanupNetworkBinding(ctx, q.Tenant, q.App); err != nil || !deleted {
		t.Fatal("cleanup", err)
	}
}

func TestNetworkContract(t *testing.T) {
	const base = "/v1/tenants/" + networkTenant
	const groups = base + "/network-access-groups"
	const item = groups + "/" + networkID
	const binding = base + "/apps/" + networkApp + "/network-access-group"
	const dates = `"updatedByAccountId":"` + networkActor + `","createdAt":"2026-01-02T12:00:00Z","updatedAt":"2026-01-02T13:00:00Z"`
	const record = `{"id":"` + networkID + `","tenantId":"` + networkTenant + `","name":"Office","description":"","allowedCidrs":["192.0.2.0/24"],"version":"71","usedByCount":"1","usedByAppIds":["` + networkApp + `"],"enforcingCount":1,` + dates + `}`
	const policy = `{"id":"` + networkID + `","tenantId":"` + networkTenant + `","appId":"` + networkApp + `","groupId":"` + networkID + `","enabled":true,"accessPoints":["webapp"],"version":"31",` + dates + `}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("Billing-Api-Secret-Key") != "local" {
			t.Error("missing credentials")
		}
		var body map[string]any
		if r.Method == "PUT" || r.Method == "POST" {
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["actorAccountId"] != networkActor || body["tenantId"] != networkTenant {
				t.Error(body)
			}
		} else if !strings.HasSuffix(r.URL.Path, "-binding") && q.Get("actorAccountId") != networkActor {
			t.Error(q)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + groups:
			_, _ = fmt.Fprintf(w, `{"tenantId":%q,"entitled":true,"groups":[%s]}`, networkTenant, record)
		case "GET " + item, "POST " + groups, "PUT " + item:
			if r.Method == "PUT" && (body["groupId"] != networkID || body["expectedVersion"] != float64(71)) {
				t.Error(body)
			}
			_, _ = fmt.Fprintf(w, `{"group":%s}`, record)
		case "DELETE " + item:
			if q.Get("expectedVersion") != "71" {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, `{"deleted":true}`)
		case "DELETE " + binding + "-binding":
			if len(q) != 0 {
				t.Error("cleanup must have no actor")
			}
			_, _ = fmt.Fprint(w, `{"deleted":true}`)
		case "GET " + binding, "PUT " + binding:
			if r.Method == "PUT" && (body["appId"] != networkApp || body["groupId"] != networkID || body["expectedVersion"] != float64(31) || body["enabled"] != true) {
				t.Error(body)
			}
			_, _ = fmt.Fprintf(w, `{"tenantId":%q,"appId":%q,"entitled":true,"effectiveEnabled":true,"binding":%s}`, networkTenant, networkApp, policy)
		case "GET " + binding + "/status":
			_, _ = fmt.Fprint(w, `{"entitled":true,"configured":true,"enabled":true,"accessPoints":["webapp"]}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	exerciseNetworkContract(t, srv.URL)
}

func TestNetworkContractFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reason := r.URL.Query().Get("actorAccountId")
		if reason == "invalid" {
			_, _ = fmt.Fprint(w, `{"tenantId":"other","entitled":true,"groups":[]}`)
			return
		}
		w.WriteHeader(400)
		_, _ = fmt.Fprintf(w, `{"reason":%q}`, reason)
	}))
	defer srv.Close()
	p, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL, BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	for reason, want := range map[string]error{
		"invalid": commercial.ErrNetworkResponse, "INVALID_ARGUMENT": commercial.ErrNetworkInput,
		"NETWORK_ACCESS_FORBIDDEN": commercial.ErrNetworkForbidden, "NETWORK_ACCESS_NOT_ENTITLED": commercial.ErrNetworkUnentitled,
		"NETWORK_ACCESS_GROUP_NOT_FOUND": commercial.ErrNetworkMissing, "APP_NOT_FOUND": commercial.ErrNetworkAppMissing,
		"NETWORK_ACCESS_GROUP_NAME_CONFLICT": commercial.ErrNetworkName, "NETWORK_ACCESS_GROUP_BOUND": commercial.ErrNetworkBound,
		"NETWORK_ACCESS_VERSION_CONFLICT": commercial.ErrNetworkConflict, "INVALID_SECRET_KEY": commercial.ErrBillingUnavailable,
	} {
		if _, err := p.NetworkGroups(t.Context(), commercial.NetworkTarget{Tenant: networkTenant, Actor: reason}); !errors.Is(err, want) {
			t.Fatal(reason, err)
		}
	}
}
