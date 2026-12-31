package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/redis/go-redis/v9"
	sdk "go.opentelemetry.io/otel/sdk/trace"
)

func TestRetryDelays(t *testing.T) {
	t.Setenv("OPS_TRACE_EXPORT_MAX_ATTEMPTS", "")
	if FromEnv("test").MaxAttempts != 6 {
		t.Fatal("default")
	}
	t.Setenv("OPS_TRACE_EXPORT_MAX_ATTEMPTS", "2")
	if FromEnv("test").MaxAttempts != 2 {
		t.Fatal("override")
	}
	for i, want := range []int{10, 20, 40, 80, 160, 320, 600, 600, 600} {
		if retryDelay(i+1) != time.Duration(want)*time.Second {
			t.Fatal(i)
		}
	}
}

func TestApplicationRetry(t *testing.T) {
	for _, test := range []string{"rotation", "deactivated", "switch", "exhausted", "one", "lost", "partial", "rejected", "wrong-scope"} {
		t.Run(test, func(t *testing.T) {
			ctx := t.Context()
			store := miniredis.RunT(t)
			cache := redis.NewClient(&redis.Options{Addr: store.Addr()})
			defer func() { _ = cache.Close() }()
			var sends atomic.Int32
			var sent []byte
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				n := sends.Add(1)
				if n == 1 {
					if r.Header.Get("Authorization") != "private-1" {
						t.Error("wrong initial destination")
					}
					sent = body
					switch test {
					case "lost":
						c, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = c.Close()
					case "partial":
						w.Header().Set("Content-Type", "application/json")
						_, _ = io.WriteString(w, `{"partialSuccess":{"rejectedSpans":"1"}}`)
					case "rejected":
						w.WriteHeader(400)
					default:
						w.WriteHeader(429)
					}
					return
				}
				if r.Header.Get("Authorization") != "private-2" || !bytes.Equal(sent, body) {
					t.Error("stale authorization or changed trace")
				}
				if n == 2 || test == "exhausted" {
					w.WriteHeader(503)
				}
			}))
			defer remote.Close()
			scope := Scope{Tenant: "tenant", App: "app"}
			d := Destination{Provider: "langfuse", Endpoint: remote.URL + "/v1/traces", Headers: map[string]string{"Authorization": "private-1"}}
			makeExporter := func() applications {
				a := applicationExporter(func(_ context.Context, key Scope) (Destination, error) {
					if key != scope {
						t.Error("scope mismatch")
					}
					return d, nil
				}, time.Second)
				a.transport = remote.Client().Transport
				a.queue = db.DeliveryQueue{Cache: cache, Prefix: "test:trace", ScheduleTTL: 24 * time.Hour}
				a.attempts = 3
				if test == "one" {
					a.attempts = 1
				}
				return a
			}
			a := makeExporter()
			tp := sdk.NewTracerProvider()
			defer func() { _ = tp.Shutdown(ctx) }()
			p := Provider{appTracer: tp.Tracer("test")}
			_, span := p.Start(ctx, "chat.generate", Operation{Scope: scope})
			span.End(Outcome{Status: "succeeded"})
			first := a.ExportSpans(ctx, []sdk.ReadOnlySpan{span.app.(sdk.ReadOnlySpan)})
			if sends.Load() != 1 {
				t.Fatal("first send missing")
			}
			switch test {
			case "one", "lost", "partial", "rejected":
				if first == nil || len(store.Keys()) != 0 {
					t.Fatal("unexpected retry", first)
				}
				return
			}
			if first != nil {
				t.Fatal(first)
			}
			d.Headers = map[string]string{"Authorization": "private-2"}
			d.Updated = time.Now()
			switch test {
			case "deactivated":
				d = Destination{}
			case "switch":
				d.Provider = "langsmith"
			}
			for attempt := 2; attempt <= 3; attempt++ {
				a := makeExporter()
				if ok, err := a.retry(ctx); ok || err != nil {
					t.Fatal("early retry", ok, err)
				}
				due := a.queue.Prefix + ":due"
				ids, err := cache.ZRangeWithScores(ctx, due, 0, -1).Result()
				if err != nil || len(ids) != 1 {
					t.Fatal(ids, err)
				}
				when := time.UnixMilli(int64(ids[0].Score))
				if delta := time.Until(when); delta <= 0 || delta > retryDelay(attempt-1) {
					t.Fatal(delta)
				}
				id := ids[0].Member.(string)
				key := a.queue.Prefix + ":body:" + id
				raw, err := cache.Get(ctx, key).Result()
				var b exportBatch
				if err != nil || strings.Contains(raw, remote.URL) || strings.Contains(raw, "private-") || json.Unmarshal([]byte(raw), &b) != nil || !b.valid(id) || b.Attempt != attempt {
					t.Fatal("bad queued trace")
				}
				if test == "wrong-scope" {
					b.Tenant = "other"
					buf, _ := json.Marshal(b)
					if err := cache.Set(ctx, key, buf, time.Hour).Err(); err != nil {
						t.Fatal(err)
					}
				}
				if err := cache.ZAddXX(ctx, due, redis.Z{Member: id, Score: 0}).Err(); err != nil {
					t.Fatal(err)
				}
				var wg sync.WaitGroup
				var claims, failures atomic.Int32
				for range 8 {
					wg.Go(func() {
						worked, err := a.retry(ctx)
						if worked {
							claims.Add(1)
						}
						if err != nil {
							failures.Add(1)
						}
					})
				}
				wg.Wait()
				if test == "wrong-scope" {
					if sends.Load() != 1 || claims.Load() != 0 || failures.Load() != 1 {
						t.Fatal("accepted changed tenant")
					}
					break
				}
				if claims.Load() != 1 {
					t.Fatal(claims.Load())
				}
				if test == "deactivated" || test == "switch" {
					if sends.Load() != 1 {
						t.Fatal("sent to new provider")
					}
					break
				}
				if sends.Load() != int32(attempt) || (failures.Load() == 1) != (test == "exhausted" && attempt == 3) {
					t.Fatal(sends.Load(), failures.Load())
				}
			}
			if len(store.Keys()) != 0 {
				t.Fatal(store.Keys())
			}
		})
	}
}
