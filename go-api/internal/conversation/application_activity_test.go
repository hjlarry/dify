package conversation_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
)

// Resolving one span per batch checks production dispatch without giving
// a tenant any network endpoint.
func (h *host) applicationExports() func(int) {
	t := h.t
	t.Helper()
	var n atomic.Int32
	cfg := telemetry.Config{Capacity: 32, Batch: 1, Delay: time.Hour, Timeout: 3 * time.Second}
	p, err := telemetry.New(t.Context(), cfg, func(ctx context.Context, sc telemetry.Scope) (telemetry.Destination, error) {
		if sc.App != h.req.App || sc.Tenant != h.c.Tenant {
			t.Error("wrong app exporter")
		}
		n.Add(1)
		return telemetry.Destination{}, nil
	})
	if err != nil || p == nil {
		t.Fatal(err)
	}
	h.s.Workflows.Telemetry = p
	t.Cleanup(p.Close)
	return func(want int) {
		t.Helper()
		p.Close()
		if got := n.Load(); int(got) != want {
			t.Fatal("application spans", got, want)
		}
	}
}

func TestAppSpansWithoutEnterprise(t *testing.T) {
	h := newHost(t, greeting)
	h.chatRule(sensitive)
	h.credentials()
	check := h.applicationExports()
	body := chatBody()
	body["query"] = "拦截"
	msg := h.json("POST", chatPath, body, 200)
	h.json("POST", conversations+"/"+msg["conversation_id"].(string)+"/name", obj{"user": "visitor", "auto_generate": true}, 200)
	h.exec(`UPDATE workflows SET features='{"suggested_questions_after_answer":{"enabled":true}}' WHERE id=$1`, h.version)
	path := "/v1/messages/" + msg["message_id"].(string) + "/suggested?user="
	h.json("GET", path+"stranger", nil, 404)
	h.json("GET", path+"visitor", nil, 200)
	check(4)
}
