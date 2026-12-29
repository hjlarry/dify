package conversation_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (h *host) openWeb() {
	h.t.Helper()
	h.exec(`INSERT INTO sites(app_id,title,code,default_language,customize_token_strategy,custom_disclaimer) VALUES($1,'Web','web-code','en-US','not_allow','')`, h.req.App)
	h.passport = h.json("GET", "/api/passport?user_id=web-visitor", nil, 200)["access_token"].(string)
}

func TestWebChatDirectAndAgent(t *testing.T) {
	const path = "/api/chat-messages"
	t.Run("chat", func(t *testing.T) {
		h := newHost(t, greeting)
		h.credentials()
		h.legacy("chat", "你好 {{name}}")
		h.openWeb()
		b := chatBody()
		b["connection_revision"] = uuid.NewString()
		h.json("POST", path, b, 400)
		delete(b, "connection_revision")
		first := h.json("POST", path, b, 200)
		if first["answer"] != "hello world" || first["metadata"].(obj)["usage"] != nil {
			t.Fatal(first)
		}
		b["conversation_id"], b["response_mode"] = first["conversation_id"], "streaming"
		events := h.stream(path, b)
		if len(events) != 3 || events[2]["event"] != "message_end" || events[2]["metadata"].(obj)["usage"] != nil {
			t.Fatal(events)
		}
		if p := h.json("GET", "/v1/conversations?user=visitor", nil, 200); len(p["data"].([]any)) != 0 {
			t.Fatal("body user changed owner", p)
		}
	})
	t.Run("agent", func(t *testing.T) {
		h := newHost(t, greeting)
		h.credentials()
		a, v := h.nativeApp(agentSoul)
		h.publishAgent(a, v, 1)
		h.openWeb()
		runID := uuid.NewString()
		h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/runs":
				_ = json.NewEncoder(w).Encode(run.AgentRun{ID: runID, Status: "running"})
			case "/runs/" + runID + "/events/sse":
				agentEvent(w, runID, "1", "run_succeeded", "", obj{"output": obj{"text": "回答"}, "usage": obj{"total_tokens": 7}, "session_snapshot": obj{"schema_version": 2, "layers": obj{"history": "private"}}})
			default:
				t.Error(r.URL)
				w.WriteHeader(404)
			}
		})
		b := chatBody()
		b["response_mode"] = "blocking"
		h.json("POST", path, b, 400)
		delete(b, "response_mode")
		events := h.stream(path, b)
		if len(events) != 2 || events[0]["answer"] != "回答" || events[1]["metadata"].(obj)["usage"] != nil {
			t.Fatal(events)
		}
	})
}

func TestApplicationTraceAfterDirectChat(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.legacy("chat", "你好 {{name}}")
	h.openWeb()
	var seen []telemetry.Scope
	provider, err := telemetry.New(t.Context(), telemetry.Config{
		Service: "dify-api", Delay: time.Minute, Timeout: 3 * time.Second, Capacity: 32, Batch: 16,
	}, func(_ context.Context, key telemetry.Scope) (telemetry.Destination, error) {
		seen = append(seen, key)
		return telemetry.Destination{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h.s.Workflows.Telemetry = provider
	reply := h.json("POST", "/api/chat-messages", chatBody(), 200)
	provider.Close()
	if reply["answer"] != "hello world" || len(seen) != 1 || seen[0].Tenant != h.c.Tenant || seen[0].App != h.req.App {
		t.Fatal(seen)
	}
}
