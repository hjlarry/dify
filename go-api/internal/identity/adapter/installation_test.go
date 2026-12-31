package adapter_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/adapter"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestInstanceReporter(t *testing.T) {
	ctx := t.Context()
	var requests atomic.Int32
	received := make(chan map[string]any, 8)
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var body map[string]any
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("event request")
		}
		received <- body
		w.WriteHeader(204)
	}))
	defer ok.Close()
	failure := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, ok.URL, http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(503)
	}))
	now := time.Date(2026, 10, 7, 8, 15, 43, 723000000, time.FixedZone("CST", 8*3600))
	setup := domain.Instance{ID: "demo-installation", Version: "1.17.9", Setup: now.Add(-24 * time.Hour)}
	send := func(endpoint string, install bool) bool {
		return adapter.NewInstanceReporter(config.CommunityTelemetry{Endpoint: endpoint, Fallback: ok.URL, Timeout: time.Second})(ctx, setup, install, now)
	}
	if send(failure.URL, false) || send(failure.URL+"/redirect", false) || requests.Load() != 2 {
		t.Fatal("HTTP failure should not contact fallback")
	}
	failure.Close()
	if !send(failure.URL, true) || !send(ok.URL, false) || requests.Load() != 4 {
		t.Fatal("transport fallback")
	}
	install, heartbeat := <-received, <-received
	if len(install) != 10 || install["event"] != "install" || install["installed_at"] != "2026-10-06T00:15:43Z" || install["version"] != setup.Version {
		t.Fatal(install)
	}
	if len(heartbeat) != 9 || heartbeat["event"] != "heartbeat" || heartbeat["version"] != "1.21.1" || heartbeat["installed_at"] != nil {
		t.Fatal(heartbeat)
	}
	for _, body := range []map[string]any{install, heartbeat} {
		if body["instance_id"] != setup.ID || body["deployment_type"] != "unknown" || body["edition"] != "COMMUNITY" || body["schema_version"] != float64(1) || body["os"] == nil || body["arch"] == nil || body["sent_at"] != "2026-10-07T00:15:43Z" {
			t.Fatal(body)
		}
	}
	if adapter.NewInstanceReporter(config.CommunityTelemetry{}) != nil {
		t.Fatal("missing endpoint enabled")
	}
}
