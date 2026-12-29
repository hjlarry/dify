package domain

import (
	"bytes"
	"encoding/json"
	"slices"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// ToolActivity is the only part of a stored tool_meta_str that belongs in
// a public thought. Legacy observations are plain text, never activity data.
type ToolActivity struct {
	ID     string               `json:"id"`
	Run    string               `json:"run_id"`
	Call   string               `json:"tool_call_id"`
	Name   string               `json:"tool_name"`
	Status string               `json:"status"`
	Error  *string              `json:"error"`
	Limit  *run.ToolDisposition `json:"call_limit"`
}

func Activity(metadata string) *ToolActivity {
	var sidecar struct {
		Activity json.RawMessage `json:"agent_v2_tool_activity"`
	}
	if json.Unmarshal([]byte(metadata), &sidecar) != nil || len(sidecar.Activity) == 0 {
		return nil
	}
	var a ToolActivity
	dec := json.NewDecoder(bytes.NewReader(sidecar.Activity))
	dec.DisallowUnknownFields()
	if dec.Decode(&a) != nil || a.Run == "" || a.Call == "" || a.Name == "" || a.ID != a.Run+":"+a.Call || !slices.Contains([]string{"started", "running", "succeeded", "failed", "cancelled", "not_executed"}, a.Status) {
		return nil
	}
	denied := a.Limit != nil && a.Limit.Status == "not_executed"
	if (a.Status == "not_executed") != denied {
		return nil
	}
	if a.Limit != nil {
		var v map[string]any
		if json.Unmarshal(sidecar.Activity, &v) != nil || run.ParseToolDisposition(v["call_limit"]) == nil {
			return nil
		}
		if a.Limit.Status == "unconfirmed" && a.Status != "failed" && a.Status != "cancelled" {
			return nil
		}
	}
	return &a
}

// StoredThought projects the same public tool activity on message history
// and Agent log pages. Never copy the complete tool metadata into a response.
type StoredThought struct {
	ID, Message, Chain                        string
	Position                                  int32
	Created                                   int64
	Thought, Answer, Tool, Input, Observation *string
	Files, Labels, Meta                       string
}

func (t StoredThought) Public() map[string]any {
	var files []string
	if json.Unmarshal([]byte(t.Files), &files) != nil || files == nil {
		files = []string{}
	}
	var labels map[string]any
	if json.Unmarshal([]byte(t.Labels), &labels) != nil || labels == nil {
		labels = map[string]any{}
	}
	var chain any
	if t.Chain != "" {
		chain = t.Chain
	}
	item := map[string]any{"id": t.ID, "chain_id": chain, "message_id": t.Message, "position": t.Position,
		"thought": t.Thought, "answer": t.Answer, "tool": t.Tool, "tool_labels": labels, "tool_input": t.Input,
		"created_at": t.Created, "observation": t.Observation, "files": files}
	if a := Activity(t.Meta); a != nil {
		item["tool_activity"] = a
	}
	return item
}
