package usecase

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestPublicWorkflowProjection(t *testing.T) {
	for _, tc := range []struct {
		kind string
		data string
		keep string
	}{
		{"node_started", `{"node_id":"1","inputs":{"a":"PRIVATE"},"extras":{"icon":"PRIVATE"},"agent_strategy":"PRIVATE","inputs_truncated":"PRIVATE"}`, `"extras":{}`},
		{"node_finished", `{"node_id":"1","inputs":"PRIVATE","outputs":"PRIVATE","files":["PRIVATE"],"process_data":"PRIVATE","execution_metadata":"PRIVATE","error":"PRIVATE","status":"succeeded"}`, `"outputs":null`},
		{"node_retry", `{"node_id":"1","error":"PRIVATE","retry_index":2,"inputs":"PRIVATE","files":["PRIVATE"]}`, `"retry_index":2`},
		{"iteration_started", `{"id":"1","inputs":"PRIVATE"}`, `"id":"1"`},
		{"loop_started", `{"id":"1","inputs":"PRIVATE"}`, `"id":"1"`},
		{"loop_next", `{"index":2,"pre_loop_output":"PRIVATE"}`, `"index":2`},
		{"iteration_completed", `{"outputs":"PRIVATE","inputs":"PRIVATE","execution_metadata":"PRIVATE","steps":2,"total_tokens":"PRIVATE"}`, `"steps":2`},
		{"loop_completed", `{"outputs":"PRIVATE","inputs":"PRIVATE","execution_metadata":"PRIVATE","steps":3,"total_tokens":"PRIVATE"}`, `"steps":3`},
		{"workflow_paused", `{"reasons":[{"form_id":"form"}],"total_tokens":"PRIVATE"}`, `"form_id":"form"`},
		{"workflow_finished", `{"outputs":{"n":9007199254740993},"total_tokens":"PRIVATE"}`, `"n":9007199254740993`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			raw := json.RawMessage(`{"event":"` + tc.kind + `","data":` + tc.data + `,"task_id":"task","workflow_run_id":"run"}`)
			frames := []domain.StreamEvent{{Kind: tc.kind, Body: raw}, {Kind: "error", Body: json.RawMessage(`{"event":"error"}`)}}
			for _, origin := range []string{"web-app", "service-api", "debugger"} {
				s := Subscription{Origin: origin, Chat: &domain.Reply{ID: "message", Conversation: "conv"}}
				var sent bool
				err := s.Follow(t.Context(), 0, frames, func(ev domain.StreamEvent) error {
					if ev.Kind == "error" {
						return nil
					}
					sent = true
					if ev.Kind != tc.kind || !bytes.Contains(ev.Body, []byte(tc.keep)) && origin == "web-app" ||
						!bytes.Contains(ev.Body, []byte(`"message_id":"message"`)) || bytes.Contains(ev.Body, []byte("PRIVATE")) == (origin == "web-app") {
						t.Fatalf("%s %s", origin, ev.Body)
					}
					return nil
				})
				if err != nil || !sent {
					t.Fatal(err)
				}
			}
		})
	}
	if _, err := publicFrame(domain.StreamEvent{Kind: "node_finished", Body: []byte(`{"data":null}`)}); err == nil {
		t.Fatal("invalid node payload exposed")
	}
	for _, kind := range []string{"iteration_next", "reasoning_chunk", "human_input_required", "text_chunk"} {
		e, _ := Frame(domain.Job{}, kind, engine.Fields{"text": "hi"})
		got, err := publicFrame(e)
		if err != nil || !bytes.Equal(got.Body, e.Body) {
			t.Fatal(kind, err)
		}
	}
}
