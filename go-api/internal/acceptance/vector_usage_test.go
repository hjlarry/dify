package acceptance_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestVectorUsageRefreshRestart(t *testing.T) {
	ctx, pg := t.Context(), pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	api := d.start("api")
	d.Login()
	ds := d.JSON("POST", "datasets", object{"name": "Archive", "indexing_technique": "economy"}, 201)["id"].(string)
	key := d.JSON("POST", "datasets/api-keys", object{"dataset_ids": []string{ds}}, 200)["token"].(string)
	path := "/v1/datasets/" + ds
	doc := d.json(key, "POST", path+"/document/create-by-text", object{"name": "Notes", "text": "Trace the cleanup.", "indexing_technique": "economy", "process_rule": object{"mode": "automatic"}}, 200)["document"].(object)["id"].(string)
	worker := d.start("worker")
	check := func(condition string) bool {
		t.Helper()
		var ok bool
		if err := pg.QueryRow(ctx, "SELECT "+condition, ds).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	d.await("index", func() bool {
		return check("EXISTS(SELECT FROM documents WHERE dataset_id=$1 AND indexing_status='completed')")
	})
	worker()
	d.service(key, "DELETE", path+"/documents/"+doc, nil, 204)
	api()
	if !check("EXISTS(SELECT FROM go_knowledge_jobs WHERE dataset_id=$1 AND kind='purge')") {
		t.Fatal("missing purge")
	}
	// Restart with Cloud billing and an unavailable quota service on the
	// first call. The upload and purge must finish independently of billing.
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/v1/subscription/vector-space" || q.Get("tenant_id") != d.Tenant || q.Get("bypass_cache") != "true" || r.Header.Get("Billing-Api-Secret-Key") != "test-billing" {
			t.Error("unexpected billing request", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"size":0,"limit":"60","usage_unknown":false}`))
	}))
	t.Cleanup(server.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=CLOUD", "BILLING_API_URL="+server.URL, "BILLING_API_SECRET_KEY=test-billing")
	worker = d.start("worker")
	d.await("billing retry without a pending cleanup", func() bool {
		return check(`EXISTS(SELECT FROM go_knowledge_jobs WHERE dataset_id=$1 AND kind='vector_usage' AND attempt=1 AND lease IS NULL AND available_at>now())
          AND NOT EXISTS(SELECT FROM go_knowledge_jobs WHERE dataset_id=$1 AND kind IN ('purge','files'))
          AND NOT EXISTS(SELECT FROM documents WHERE dataset_id=$1)`)
	})
	worker()
	pgtest.Exec(t, pg, "UPDATE go_knowledge_jobs SET available_at=now() WHERE dataset_id=$1 AND kind='vector_usage'", ds)
	d.start("worker")
	d.start("worker")
	d.await("billing acknowledgement", func() bool { return check("NOT EXISTS(SELECT FROM go_knowledge_jobs WHERE dataset_id=$1)") })
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
