package usecase

import (
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// publicFrame is applied at the reader, including replay and reconnect, so
// the journal remains usable for the owning app's detailed run history.
// Preserve raw numbers and the distinction between omitted and null fields.
func publicFrame(event domain.StreamEvent) (domain.StreamEvent, error) {
	switch event.Kind {
	case "node_started", "node_finished", "node_retry",
		"iteration_started", "iteration_completed", "loop_started", "loop_completed", "loop_next",
		"workflow_finished", "workflow_paused":
	default:
		return event, nil
	}
	var envelope, data map[string]json.RawMessage
	if json.Unmarshal(event.Body, &envelope) != nil || json.Unmarshal(envelope["data"], &data) != nil || data == nil {
		return domain.StreamEvent{}, domain.ErrRunConflict
	}
	switch event.Kind {
	case "node_started", "node_finished", "node_retry":
		visible := map[string]json.RawMessage{"inputs": nil}
		for _, k := range []string{"id", "node_id", "node_type", "title", "index", "predecessor_node_id", "created_at", "iteration_id", "loop_id"} {
			visible[k] = data[k]
		}
		if event.Kind == "node_started" {
			visible["extras"] = json.RawMessage("{}")
		} else {
			for _, k := range []string{"status", "elapsed_time", "finished_at"} {
				visible[k] = data[k]
			}
			for _, k := range []string{"process_data", "outputs", "error", "execution_metadata"} {
				visible[k] = nil
			}
			visible["files"] = json.RawMessage("[]")
			if event.Kind == "node_retry" {
				visible["retry_index"] = data["retry_index"]
			}
		}
		data = visible
	case "iteration_started", "loop_started":
		delete(data, "inputs")
	case "loop_next":
		delete(data, "pre_loop_output")
	case "iteration_completed", "loop_completed":
		for _, k := range []string{"inputs", "outputs", "total_tokens", "execution_metadata"} {
			delete(data, k)
		}
	case "workflow_finished", "workflow_paused":
		delete(data, "total_tokens")
	}
	var err error
	envelope["data"], err = json.Marshal(data)
	if err != nil {
		return domain.StreamEvent{}, err
	}
	event.Body, err = json.Marshal(envelope)
	return event, err
}
