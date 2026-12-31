package httpclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestQuotaReservationLifecycle(t *testing.T) {
	var mu sync.Mutex
	var sequence []string
	log := func(event string) { mu.Lock(); defer mu.Unlock(); sequence = append(sequence, event) }
	check := func(expected ...string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if !reflect.DeepEqual(sequence, expected) {
			t.Fatalf("got %v, want %v", sequence, expected)
		}
		sequence = nil
	}
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Billing-Api-Secret-Key") != "local" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("incorrect quota headers or method")
			w.WriteHeader(400)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body["tenant_id"] != "t" || body["feature_key"] != "api_rate_limit" || body["bucket"] != "" {
			t.Errorf("scope %v", body)
		}
		switch r.URL.Path {
		case "/quota-host/v1/quota/reserve":
			id := body["request_id"].(string)
			log("reserve:" + id)
			if body["amount"] != float64(3) || body["meta"] == nil {
				t.Errorf("reserve %+v", body)
			}
			switch id {
			case "deny":
				id = ""
			case "error":
				w.WriteHeader(503)
				return
			case "bad":
				_, _ = fmt.Fprint(w, `{"reservation_id":"missing-balances"}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"reservation_id":%q,"available":"9","reserved":"3"}`, id)
		case "/quota-host/v1/quota/commit":
			id := body["reservation_id"].(string)
			log(fmt.Sprint("commit:", id, ":", body["actual_amount"]))
			if id == "retry" && attempts.Add(1) == 1 {
				_, _ = fmt.Fprint(w, `{}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"available":"9","reserved":"0","refunded":0}`)
		case "/quota-host/v1/quota/release":
			if _, ok := body["actual_amount"]; ok {
				t.Error("release cannot commit usage")
			}
			log("release:" + body["reservation_id"].(string))
			_, _ = fmt.Fprint(w, `{"available":12,"reserved":0,"released":3}`)
		default:
			t.Errorf("path %v", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL + "/v1/", BillingQuotaAPIURL: srv.URL + "/quota-host/v1", BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	q := commercial.QuotaRequest{TenantID: "t", Resource: commercial.Workflow, Amount: 3}
	acquire := func(context.Context) (func(), error) { log("acquire"); return func() { log("exit") }, nil }
	for _, id := range []string{"deny", "error", "bad"} {
		q.RequestID = id
		if _, err := commercial.Admit(ctx, p, q, acquire); err == nil || (id == "deny") != errors.Is(err, commercial.ErrQuotaExceeded) {
			t.Fatalf("%s: %v", id, err)
		}
		check("reserve:" + id)
	}
	busy := errors.New("concurrency limit")
	q.RequestID = "busy"
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	_, err = commercial.Admit(child, p, q, func(context.Context) (func(), error) { log("limit"); cancel(); return nil, busy })
	if !errors.Is(err, busy) {
		t.Fatal(err)
	}
	check("reserve:busy", "limit", "release:busy")
	q.RequestID = "run"
	exit, err := commercial.Admit(ctx, p, q, acquire)
	if err != nil {
		t.Fatal(err)
	}
	exit()
	check("reserve:run", "acquire", "commit:run:3", "exit")

	q.RequestID = "retry"
	r, err := commercial.Reserve(ctx, p, q)
	if err != nil {
		t.Fatal(err)
	}
	if r.Commit(ctx, 2) == nil || !errors.Is(r.Refund(ctx), commercial.ErrSettlementConflict) || !errors.Is(r.Commit(ctx, 3), commercial.ErrSettlementConflict) {
		t.Fatal("uncertain settlement must retry the original debit")
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if err := r.Commit(ctx, 2); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if err := r.Refund(ctx); err != nil {
		t.Fatal(err)
	}
	check("reserve:retry", "commit:retry:2", "commit:retry:2")
	// A new delivery reuses the same client request ID and reservation ID.
	again, err := commercial.Reserve(ctx, p, q)
	if err != nil || again.Commit(ctx, 2) != nil {
		t.Fatalf("redelivery: %v", err)
	}
	check("reserve:retry", "commit:retry:2")
	q.RequestID = "refund"
	r, err = commercial.Reserve(ctx, p, q)
	if err != nil || r.Refund(ctx) != nil || r.Refund(ctx) != nil || !errors.Is(r.Commit(ctx, 1), commercial.ErrSettlementConflict) {
		t.Fatalf("refund: %v", err)
	}
	check("reserve:refund", "release:refund")
	q.Amount = 0
	if _, err = commercial.Reserve(ctx, p, q); !errors.Is(err, commercial.ErrInvalidQuota) {
		t.Fatal(err)
	}
	check()
}

func TestCloudFeaturesAndBalances(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Billing-Api-Secret-Key") != "local" {
			t.Error("missing billing credential")
		}
		q := r.URL.Query()
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/account/in-freeze":
			if q.Get("email") != "user+test@example.org" {
				t.Error("address changed")
			}
			_, _ = fmt.Fprint(w, `{"data":true,"freezeType":"email_domain_suspended"}`)
		case "GET /v1/subscription/knowledge-rate-limit":
			if q.Get("tenant_id") != "t" {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, `{"subscription_plan":"team","limit":"45"}`)
		case "GET /v1/subscription/info":
			if q.Get("exclude_vector_space") != "false" || q.Get("tenant_id") != "t" {
				t.Errorf("subscription query %v", q)
			}
			_, _ = fmt.Fprint(w, `{"enabled":true,"subscription":{"plan":"team","interval":"month","paid_period_end":"123"},"members":{"size":"10","limit":"20"},"apps":{"size":2,"limit":-1},"vector_space":{"size":1.25,"limit":"50"},"knowledge_rate_limit":{"size":0,"limit":100},"documents_upload_quota":{"size":"0","limit":"10"},"docs_processing":"priority","model_load_balancing_enabled":true,"next_credit_reset_date":"100","workflow_max_tree_depth":"8"}`)
		case "GET /v1/quota/info":
			_, _ = fmt.Fprint(w, `{"trigger_event":{"usage":2,"limit":3,"reset_date":-1},"api_rate_limit":{"usage":"21","limit":"500","reset_date":"200"}}`)
		case "GET /v1/quota/balance":
			if q.Get("feature_key") != "credit_pool" || q.Get("tenant_id") != "t" {
				t.Errorf("incorrect bucket scope %v", q)
			}
			if q.Get("bucket") == "paid" {
				_, _ = fmt.Fprint(w, `{"quota":"100","usage":75,"reserved":"3","available":22,"exhausted_at":0}`)
			} else if q.Get("bucket") == "trial" {
				_, _ = fmt.Fprint(w, `{"quota":"10","usage":"10","reserved":"0","available":"0","exhausted_at":"99"}`)
			} else {
				t.Error("unexpected credit pool")
			}
		case "POST /v1/quota/consume-capped":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["bucket"] != "paid" || body["feature_key"] != "credit_pool" || body["request_id"] != "usage" || body["amount"] != float64(30) {
				t.Errorf("usage %+v", body)
			}
			_, _ = fmt.Fprint(w, `{"quota":"100","usage":"97","deducted":"22","available":"0","reserved":"3"}`)
		default:
			t.Errorf("path %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL, BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if limit, err := p.KnowledgeRateLimit(ctx, "t"); err != nil || limit != 45 {
		t.Fatal(limit, err)
	}
	ent, err := p.GetTenantEntitlements(ctx, "t")
	if err != nil || ent.Plan != "team" || !ent.BillingEnabled || ent.Limits["apps"] != -1 || ent.Limits["workflow_max_tree_depth"] != 8 || ent.Quotas["vector_space"].Size != 1.25 || ent.CreditBucket() != "paid" {
		t.Fatalf("entitlements %+v: %v", ent, err)
	}
	ent.Plan = "sandbox"
	if ent.CreditBucket() != "trial" {
		t.Fatal("sandbox charged to paid bucket")
	}
	m, err := p.Meters(ctx, "t")
	if err != nil || m[commercial.Workflow].Usage != 21 || m[commercial.Trigger].Limit != 3 || len(m) != 2 {
		t.Fatalf("meters %+v %v", m, err)
	}
	frozen, err := p.FreezeType(ctx, "user+test@example.org")
	if err != nil || frozen != "email_domain_suspended" {
		t.Fatalf("freeze %s %v", frozen, err)
	}
	paid, err := p.Balance(ctx, "t", "paid")
	if err != nil || paid.Available != 22 || paid.Remaining() != 25 {
		t.Fatalf("paid %+v %v", paid, err)
	}
	trial, err := p.Balance(ctx, "t", "trial")
	if err != nil || trial.Remaining() != 0 || trial.ExhaustedAt != 99 {
		t.Fatalf("trial %+v %v", trial, err)
	}
	if _, err := p.Balance(ctx, "t", ""); err == nil {
		t.Fatal("empty credit bucket accepted")
	}
	n, err := p.ConsumeCapped(ctx, commercial.QuotaRequest{TenantID: "t", Resource: commercial.Credits, RequestID: "usage", Bucket: "paid", Amount: 30})
	if err != nil || n != 22 {
		t.Fatalf("charged %d %v", n, err)
	}
}
func TestVectorQuotaPreservesPartialUsage(t *testing.T) {
	for _, bypass := range []bool{false, true} {
		t.Run(fmt.Sprint(bypass), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/subscription/vector-space" || r.URL.Query().Get("tenant_id") != "workspace" || r.URL.Query().Get("bypass_cache") != fmt.Sprint(bypass) {
					t.Error("vector usage request")
				}
				_, _ = fmt.Fprint(w, `{"size":1.875,"limit":"60","usage_unknown":true}`)
			}))
			defer srv.Close()
			p, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL, BillingAPISecretKey: "local"})
			if err != nil {
				t.Fatal(err)
			}
			q, err := p.VectorSpace(t.Context(), "workspace", bypass)
			if err != nil || q.Size != 1.875 || q.Limit != 60 || !q.UsageUnknown {
				t.Fatal(q, err)
			}
		})
	}
}

func TestBillingAccountDeletion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Billing-Api-Secret-Key") != "local" {
			t.Error("missing billing authentication")
		}
		switch r.Method + " " + r.URL.Path {
		case "DELETE /v1/account":
			switch r.URL.Query().Get("accountId") {
			case "failed":
				w.WriteHeader(503)
				return
			case "empty":
				_, _ = fmt.Fprint(w, `{}`)
				return
			case "id+2":
			default:
				t.Error(r.URL)
			}
		case "POST /v1/account/delete-feedback":
			var v map[string]string
			if json.NewDecoder(r.Body).Decode(&v) != nil || len(v) != 2 || v["email"] != "x+y@example.org" || v["feedback"] != "用完了" {
				t.Error(v)
			}
		default:
			t.Error(r.Method, r.URL)
		}
		_, _ = fmt.Fprint(w, `{"message":"ok"}`)
	}))
	defer srv.Close()
	port, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL + "/v1", BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err = port.DeleteAccount(ctx, "id+2"); err != nil {
		t.Fatal(err)
	}
	if err = port.AccountDeletionFeedback(ctx, "x+y@example.org", "用完了"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"failed", "empty"} {
		if port.DeleteAccount(ctx, id) == nil {
			t.Error(id)
		}
	}
}

func exerciseRetentionContract(t *testing.T, url string) {
	t.Helper()
	api, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: url, BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if ids, err := api.CleanupExemptions(ctx); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	if ids, err := api.CleanupExemptions(ctx); err != nil || !reflect.DeepEqual(ids, []string{"11111111-1111-4111-8111-111111111111"}) {
		t.Fatal(ids, err)
	}
	var tenants []string
	want := map[string]int64{}
	for i := range 401 {
		tenant := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		tenants = append(tenants, tenant)
		switch i % 4 {
		case 0:
			want[tenant] = -1
		case 1:
			want[tenant] = 1700000000
		}
	}
	got, err := api.SandboxExpirations(ctx, tenants)
	if err != nil || !reflect.DeepEqual(want, got) {
		t.Fatal("unexpected sandbox eligibility", len(got), err)
	}
}

func TestRetentionBilling(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Billing-Api-Secret-Key") != "local" {
			t.Error("missing key")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/subscription/cleanup/whitelist":
			if calls.Add(1) == 1 {
				_, _ = fmt.Fprint(w, `{"data":[]}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"data":[{"tenant_id":"11111111-1111-4111-8111-111111111111"}]}`)
		case "POST /v1/subscription/plan/batch":
			var req struct {
				IDs []string `json:"tenant_ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.IDs) > 200 || len(req.IDs) == 0 {
				t.Error(len(req.IDs), err)
			}
			m := map[string]any{}
			for i, id := range req.IDs {
				switch i % 4 {
				case 0:
					m[id] = map[string]any{"plan": "sandbox", "expiration_date": "-1"}
				case 1:
					m[id] = map[string]any{"plan": "sandbox", "expiration_date": 1700000000}
				case 2:
					m[id] = map[string]any{"plan": "professional", "expiration_date": "-1"}
				}
			}
			m["extra"] = map[string]any{"plan": "sandbox", "expiration_date": -1}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": m})
		default:
			t.Error("unexpected endpoint", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	exerciseRetentionContract(t, srv.URL)
}

func TestRetentionBillingUncertain(t *testing.T) {
	for _, body := range []string{`{}`, `{"data":null}`, `{"data":[{}]}`, `{"data":[{"tenant_id":"invalid"}]}`, `{"data":{"a":{"plan":"sandbox"},"b":{"plan":"sandbox","expiration_date":0},"c":{"plan":"sandbox","expiration_date":"bad"},"d":{"plan":"sandbox","expiration_date":-9}}}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, body) }))
		p, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL, BillingAPISecretKey: "local"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.CleanupExemptions(t.Context()); err == nil {
			t.Error("accepted broken exemption reply", body)
		}
		if ids, _ := p.SandboxExpirations(t.Context(), []string{"a", "b", "c", "d"}); len(ids) > 0 {
			t.Error("invalid expiration", ids)
		}
		srv.Close()
	}
}
