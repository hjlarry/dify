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
