package usecase

import (
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Chatflow reuses the ordered workflow journal. Only visible answer
// fragments become message events. The task, run and message are distinct.
func ChatFrame(m *domain.Reply, ev domain.StreamEvent) (domain.StreamEvent, error) {
	if m == nil || ev.Kind == "ping" {
		return ev, nil
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(ev.Body, &body) != nil || body == nil {
		return ev, domain.ErrRunConflict
	}
	set := func(name string, value any) { body[name], _ = json.Marshal(value) }
	set("message_id", m.ID)
	set("conversation_id", m.Conversation)
	set("created_at", m.Created.Unix())
	if ev.Kind == "text_chunk" || ev.Kind == "message_replace" {
		var data map[string]json.RawMessage
		if json.Unmarshal(body["data"], &data) != nil {
			return ev, domain.ErrRunConflict
		}
		delete(body, "data")
		delete(body, "workflow_run_id")
		if ev.Kind == "text_chunk" {
			ev.Kind = "message"
			set("event", ev.Kind)
			set("id", m.ID)
			body["answer"] = data["text"]
			body["from_variable_selector"] = data["from_variable_selector"]
			if string(body["from_variable_selector"]) == "null" || body["from_variable_selector"] == nil {
				body["from_variable_selector"] = json.RawMessage("[]")
			}
		} else {
			body["answer"] = data["answer"]
			set("reason", "")
		}
	}
	var err error
	ev.Body, err = json.Marshal(body)
	return ev, err
}
