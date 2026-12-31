package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func testAgent(t *testing.T, handler http.HandlerFunc, attempts int) *AgentBackend {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewAgentBackend(server.URL+"/internal/", " secret ", time.Second, attempts)
	if err != nil {
		t.Fatal(err)
	}
	client.delay = 0
	t.Cleanup(client.Close)
	return client
}

func agentRequest() domain.AgentRunRequest {
	return domain.AgentRunRequest{Composition: domain.AgentComposition{Version: 2, Layers: []domain.AgentLayer{{Name: "user_prompt", Config: map[string]any{"user": "你好"}}}}, Key: "once"}
}

func TestAgentResumeAndCancel(t *testing.T) {
	var creates, streams, cancels atomic.Int32
	client := testAgent(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing token")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /internal/runs":
			creates.Add(1)
			var body domain.AgentRunRequest
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Key != "once" || len(body.Composition.Layers) != 1 || body.Composition.Layers[0].Config["user"] != "你好" {
				t.Errorf("request %#v", body)
			}
			_, _ = fmt.Fprint(w, `{"run_id":"r","status":"running"}`)
		case "GET /internal/runs/r/events/sse":
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			n := int(streams.Add(1))
			if n > 4 || r.Header.Get("Accept") != "text/event-stream" || r.URL.Query().Get("after") != []string{"", "0-0", "1-0", "1-0", "2-0"}[n] {
				t.Error(n, r.URL)
				w.WriteHeader(400)
				return
			}
			_, _ = fmt.Fprint(w, ": heartbeat\n\n")
			switch n {
			case 1:
				_, _ = fmt.Fprint(w, "id: 1-0\nevent: run_started\ndata: {\"type\":\"run_started\",\"run_id\":\"r\"}\n\ndata: {\"interrupted\":")
			case 3:
				_, _ = fmt.Fprint(w, `data: {"id":"1-0","type":"run_started","run_id":"r"}

id: 2-0
data: {"id":"2-0","type":"pydantic_ai_event","run_id":"r",
data: "agent_message_delta":"你好","data":{}}

`)
			case 4:
				_, _ = fmt.Fprint(w, `data: {"id":"3-0","type":"run_succeeded","run_id":"r","data":{"session_snapshot":{"schema_version":2,"layers":{}},"output":"你好"}}

data: bad

`)
			}
		case "POST /internal/runs/r/cancel":
			cancels.Add(1)
			var reason map[string]string
			if json.NewDecoder(r.Body).Decode(&reason) != nil || reason["reason"] != "user" {
				t.Error(reason)
			}
			_, _ = fmt.Fprint(w, `{"run_id":"r","status":"cancelled"}`)
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
		}
	}, 2)
	ctx := t.Context()
	run, err := client.Create(ctx, agentRequest())
	if err != nil || run.ID != "r" {
		t.Fatal(run, err)
	}
	var ids []string
	var answer string
	if err = client.Events(ctx, run.ID, "", func(e domain.AgentEvent) error {
		ids = append(ids, e.ID)
		answer += e.Delta
		if e.Terminal() && e.Data["output"] != answer {
			t.Error(e)
		}
		return nil
	}); err != nil || !slices.Equal(ids, []string{"1-0", "2-0", "3-0"}) || answer != "你好" {
		t.Fatal(err, ids, answer)
	}
	if err = client.Cancel(ctx, run.ID, "user"); err != nil || creates.Load() != 1 || cancels.Load() != 1 || streams.Load() != 4 {
		t.Fatal(err, creates.Load(), cancels.Load(), streams.Load())
	}
}

func TestAgentStreamBoundary(t *testing.T) {
	for _, tc := range []struct {
		frame string
		want  error
		calls int32
	}{
		{"", domain.ErrAgentInterrupted, 3},
		{`data: {"run_id":"r","type":"run_started"}`, domain.ErrAgentInterrupted, 1},
		{`data: {"run_id":"other","type":"run_started"}`, domain.ErrAgentStream, 1},
		{`data: {"run_id":"r","type":"bad"}`, domain.ErrAgentStream, 1},
		{`data: {"run_id":"r","type":"run_succeeded","data":{"output":3}}`, domain.ErrAgentStream, 1},
		{`id: 4-0
data: {"id":"3-0","run_id":"r","type":"run_cancelled"}`, domain.ErrAgentStream, 1},
		{`event: run_started
data: {"run_id":"r","type":"run_cancelled"}`, domain.ErrAgentStream, 1},
		{`data: xyz`, domain.ErrAgentStream, 1},
		{`data: {"id":"1-0","run_id":"r","type":"run_started"}`, domain.ErrAgentInterrupted, 1},
		{`data: {"run_id":"r","type":"run_cancelled"}`, nil, 1},
	} {
		var calls atomic.Int32
		client := testAgent(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, tc.frame+"\n\n")
		}, 2)
		err := client.Events(t.Context(), "r", "0-0", func(e domain.AgentEvent) error {
			if tc.want == domain.ErrAgentStream {
				t.Error("invalid event delivered", e)
			}
			if e.ID != "" {
				return domain.ErrAgentInterrupted
			}
			return nil
		})
		if !errors.Is(err, tc.want) || calls.Load() != tc.calls {
			t.Error(tc.frame, err, calls.Load())
		}
	}
}

func TestAgentBackendFailure(t *testing.T) {
	var calls atomic.Int32
	client := testAgent(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.Method {
		case "POST":
			http.Error(w, "private credentials", http.StatusConflict)
		default:
			http.Redirect(w, r, "/should-not-follow", http.StatusFound)
		}
	}, 1)
	ctx := t.Context()
	if _, err := client.Create(ctx, agentRequest()); !errors.Is(err, domain.ErrAgentConflict) || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	if err := client.Events(ctx, "r", "", func(domain.AgentEvent) error { return nil }); !errors.Is(err, domain.ErrAgentUnavailable) {
		t.Fatal(err)
	}
	for _, id := range []string{"", "..", "x/y"} {
		if err := client.Cancel(ctx, id, ""); !errors.Is(err, domain.ErrAgentRequest) {
			t.Error(err)
		}
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	disabled, cancel := context.WithCancel(ctx)
	cancel()
	if err := client.Events(disabled, "r", "", func(domain.AgentEvent) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAgentIdle(t *testing.T) {
	var streams atomic.Int32
	client := testAgent(t, func(w http.ResponseWriter, r *http.Request) {
		streams.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}, 1)
	client.idle = 30 * time.Millisecond
	err := client.Events(t.Context(), "r", "", func(domain.AgentEvent) error { return nil })
	if !errors.Is(err, domain.ErrAgentInterrupted) || streams.Load() != 2 {
		t.Fatal(err, streams.Load())
	}
}
