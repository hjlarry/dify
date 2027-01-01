package domain

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const callPayloadLimit = 200 * 1024

// The Agent Call channel does not grant file access by passing a reference in
// arbitrary JSON. Only a separate, scoped handoff can create a Call file.
func hasCallFile(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		if v["dify_model_identity"] == "__dify__file__" {
			return true
		}
		for k, item := range v {
			switch k {
			case "raw", "url", "fileRef", "file_ref", "file_id", "fileId", "download_url", "downloadUrl", "related_id", "upload_file_id", "tool_file_id", "material_ids", "artifact_ref":
				return true
			}
			if hasCallFile(item) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if hasCallFile(item) {
				return true
			}
		}
	case string:
		return strings.HasPrefix(v, "dify-file-ref:") || strings.HasPrefix(v, "call-file:") || strings.HasPrefix(v, "call_file:")
	}
	return false
}

func ExternalCallText(value any) (string, error) {
	if hasCallFile(value) {
		return "", run.CallError("external_material_policy_unavailable")
	}
	text := run.CallTask(value)
	if strings.TrimSpace(text) == "" || len(text) > callPayloadLimit {
		return "", run.CallError("invalid_external_input")
	}
	return text, nil
}

func NewExternalCall(w run.CallWork, trackSeconds int) (*ExternalRun, error) {
	p, r := w.Parent, w.Record
	now := time.Now().UTC().Truncate(time.Microsecond)
	if !w.SubmissionAllowed(now) || !p.Valid() || r.Target.Kind != "external" || r.ID != w.ID || !run.CallUUID(r.Context) || len(r.Materials) > 0 {
		return nil, run.ErrCallInactive
	}
	value, err := w.InputValue()
	if err != nil {
		return nil, err
	}
	text, err := ExternalCallText(value)
	if err != nil {
		return nil, err
	}
	until := r.Deadline.Add(time.Duration(trackSeconds) * time.Second)
	return &ExternalRun{
		ID: w.ID, Message: uuid.NewString(), Agent: r.Target.ID, Revision: r.Snapshot,
		Owner:    ExternalOwner{Tenant: p.Tenant, Actor: p.User, App: &p.App, Origin: "agent_call", Role: p.StoredRole()},
		Identity: ExecutionIdentity{ID: p.ID, Node: cmp.Or(p.Execution, p.Agent), Frame: r.Context, Epoch: r.Context, WorkflowRun: p.WorkflowRun, Conversation: p.Conversation},
		Parts:    []map[string]any{{"text": text, "mediaType": "text/plain"}}, Policy: ExternalPolicy{Timeout: "end_waiting", Interval: 5},
		Fields: []ExternalOutput{}, Started: now, Logical: r.Deadline, Track: &until, State: "waiting", Remote: "unknown", Submission: "prepared", Cancel: "none",
		Job: map[string]any{},
	}, nil
}

func callData(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, item := range v {
			switch strings.ToLower(k) {
			case "authorization", "bearer", "token", "access_token", "api_key", "password":
				continue
			}
			out[k] = callData(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = callData(item)
		}
		return out
	}
	return value
}

// A Call has no workflow output declaration. Preserve the provider's text
// and structured values, stripping secret fields before persistence or logs.
func ExternalCallOutput(parts []ExternalPart) (any, bool) {
	var texts []string
	var values []any
	files := false
	for _, part := range parts {
		p := part.Data
		if _, raw := p["raw"]; raw || p["url"] != nil {
			files = true
			continue
		}
		if text, ok := p["text"].(string); ok {
			texts = append(texts, text)
			continue
		}
		if hasCallFile(p["data"]) {
			files = true
			continue
		}
		if data, ok := p["data"]; ok {
			values = append(values, callData(data))
		}
	}
	text := strings.Join(texts, "\n")
	var value any
	switch {
	case len(texts) > 0 && len(values) > 0:
		value = map[string]any{"text": text, "data": values}
	case len(texts) > 0:
		value = text
	case len(values) == 1:
		value = values[0]
	case len(values) > 1:
		value = values
	}
	if b, err := json.Marshal(value); err != nil || len(b) > callPayloadLimit {
		if s, ok := value.(string); ok {
			return strings.ToValidUTF8(s[:min(len(s), callPayloadLimit/4)], ""), files
		}
		return nil, files
	}
	return value, files
}

func (v *ExternalRun) CallState() string {
	switch {
	case v.Submission == "submission_unknown":
		return "unknown"
	case v.State == "stopped" && v.Submission == "rejected" || v.Remote == "canceled":
		return "canceled"
	case v.State == "failed" || v.Remote == "failed" || v.Remote == "rejected":
		return "failed"
	case v.State == "succeeded":
		return "completed"
	case v.Remote == "input_required":
		return "input-required"
	case v.Remote == "auth_required":
		return "auth-required"
	case v.State == "waiting":
		return "working"
	default:
		return "unknown"
	}
}

// CallObservation is the shared 1.21.1 ExternalCallSnapshot. A continuation
// requires a matching terminal Task and context in both persisted views.
func (v *ExternalRun) CallObservation() map[string]any {
	if v.Owner.Origin != "agent_call" || v.Submission == "prepared" || v.Submission == "send_started" {
		return nil
	}
	return map[string]any{
		"invocation_id": v.ID, "state": v.CallState(), "task_id": externalNullable(v.Task), "context_id": externalNullable(v.Context),
		"output": v.Outputs["result"], "reason": externalNullable(v.Error), "action": v.Job["agent_call_action"], "can_supplement": v.Job["agent_call_can_supplement"] == true,
		"version": v.CallActionVersion(), "execution_state": externalNullable(v.Remote),
	}
}

func (v *ExternalRun) CallActionVersion() int {
	switch n := v.Job["agent_call_action_version"].(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return v.Version
}

func (v *ExternalRun) ApplyCallReceipt(receipt ExternalReceipt) {
	if v.Job == nil {
		v.Job = map[string]any{}
	}
	if receipt.Action == nil {
		delete(v.Job, "agent_call_action")
		delete(v.Job, "agent_call_can_supplement")
		delete(v.Job, "agent_call_action_version")
	} else if v.Remote != receipt.State || !reflect.DeepEqual(v.Job["agent_call_action"], receipt.Action) || v.Job["agent_call_can_supplement"] != receipt.CanSupplement {
		// Repeated GetTask results must not create another actionable prompt.
		v.Job["agent_call_action"] = receipt.Action
		v.Job["agent_call_can_supplement"] = receipt.CanSupplement
		v.Job["agent_call_action_version"] = v.Version + 1
	}
	output, quarantined := ExternalCallOutput(receipt.Parts)
	if output != nil {
		v.Outputs = map[string]any{"result": output}
	}
	if quarantined {
		v.Issue = "external_files_quarantined"
	}
}

func (v *ExternalRun) CallPosts() (run.ExternalCallEvent, error) {
	event := run.ExternalCallEvent{State: v.Remote}
	if value := v.Outputs["result"]; value != nil {
		digest, err := run.CallFingerprint(value)
		if err != nil {
			return event, err
		}
		event.Posts = append(event.Posts, run.CallPost{Kind: "progress", Key: "external-progress:" + digest, Payload: value})
	}
	if action, ok := v.Job["agent_call_action"].(map[string]any); ok {
		body := maps.Clone(action)
		switch {
		case v.Remote == "auth_required":
			body["kind"] = "authorization_required"
			event.Blocked = "external_auth_required"
		case v.Job["agent_call_can_supplement"] != true:
			body["kind"] = "input_unavailable"
			event.Blocked = "external_input_unsupported"
		default:
			body["kind"] = "input_required"
		}
		event.Posts = append(event.Posts, run.CallPost{Kind: "needs_input", Key: fmt.Sprintf("external-action:%d", v.CallActionVersion()), Payload: body})
	}
	return event, nil
}
