package conversation_test

import (
	"encoding/json"
	"log/slog"
	"maps"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
)

func (h *host) activityQueue() func(map[string]int) {
	t := h.t
	t.Helper()
	t.Setenv("OTEL_SDK_DISABLED", "false")
	t.Setenv("ENTERPRISE_TELEMETRY_ENABLED", "true")
	t.Setenv("ENTERPRISE_INCLUDE_CONTENT", "false")
	t.Setenv("ENTERPRISE_OTLP_ENDPOINT", "http://127.0.0.1:1")
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	events := telemetry.NewEnterprise(t.Context(), "ENTERPRISE", "", client, nil, false, slog.Default())
	if events == nil {
		t.Fatal("missing Enterprise recorder")
	}
	h.s.Store.Events = events
	h.s.Workflows.Enterprise = events
	return func(want map[string]int) {
		t.Helper()
		const prefix = "go:enterprise_telemetry"
		ids, err := cache.ZMembers(prefix + ":due")
		if err != nil {
			t.Fatal(err)
		}
		counts := map[string]int{}
		for _, id := range ids {
			raw, err := cache.Get(prefix + ":body:" + id)
			var v struct {
				Name   string                  `json:"case"`
				Tenant string                  `json:"tenant_id"`
				App    string                  `json:"app_id"`
				Chat   *telemetry.ChatActivity `json:"activity"`
			}
			if err != nil || json.Unmarshal([]byte(raw), &v) != nil || v.Tenant != h.c.Tenant || v.App != h.req.App || strings.Contains(raw, `"details"`) || strings.Contains(raw, "configured") {
				t.Fatal("unexpected telemetry envelope")
			}
			if v.Name == "dify.dataset.retrieval" && (v.Chat.Count != 1 || len(v.Chat.Datasets) != 1) {
				t.Fatal(v.Chat)
			}
			counts[v.Name]++
		}
		if !maps.Equal(want, counts) {
			t.Fatal("activity counts", counts, want)
		}
	}
}

func TestEnterpriseActivities(t *testing.T) {
	h := newHost(t, greeting)
	h.chatRule(sensitive)
	h.credentials()
	check := h.activityQueue()
	b := chatBody()
	b["query"] = "拦截"
	msg := h.json("POST", chatPath, b, 200)
	if msg["answer"] != "换个问题" || h.count("workflow_runs") != 0 {
		t.Fatal("preset not applied")
	}
	counts := map[string]int{"dify.moderation.check": 1, "dify.message.run": 1}
	check(counts)
	conversation := msg["conversation_id"].(string)
	h.json("POST", conversations+"/"+conversation+"/name", obj{"user": "visitor", "auto_generate": true}, 200)
	counts["dify.generate_name.execution"] = 1
	check(counts)
	h.exec(`UPDATE workflows SET features='{"suggested_questions_after_answer":{"enabled":true}}' WHERE id=$1`, h.version)
	path := "/v1/messages/" + msg["message_id"].(string) + "/suggested?user="
	h.json("GET", path+"stranger", nil, 404)
	check(counts)
	h.json("GET", path+"visitor", nil, 200)
	counts["dify.suggested_question.generation"] = 1
	check(counts)
}
