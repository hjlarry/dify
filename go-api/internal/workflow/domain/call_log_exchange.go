package domain

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

type CallLogSummary struct {
	ID         string        `json:"call_id"`
	TargetKind string        `json:"target_kind"`
	Target     string        `json:"target_id"`
	TaskName   string        `json:"task_name,omitempty"`
	TaskTitle  string        `json:"task_title,omitempty"`
	Context    *string       `json:"context_id"`
	Previous   *string       `json:"previous_call_id"`
	Created    *string       `json:"created_at"`
	Last       int32         `json:"last_sequence"`
	Status     string        `json:"status"`
	Reply      string        `json:"reply_state"`
	Details    CallLogStatus `json:"status_details"`
}

type CallLogStatus struct {
	Lifecycle        string                `json:"lifecycle_status"`
	Reason           *string               `json:"reason"`
	State            *string               `json:"last_execution_state"`
	WaitReason       *string               `json:"wait_ended_reason"`
	StopReason       *string               `json:"stop_requested_reason"`
	StopSource       *string               `json:"stop_confirmed_source"`
	Deadline         *string               `json:"deadline_at"`
	WaitEnded        *string               `json:"wait_ended_at"`
	StopRequested    *string               `json:"stop_requested_at"`
	CancelDispatched *string               `json:"cancel_dispatched_at"`
	StopConfirmed    *string               `json:"stop_confirmed_at"`
	Terminal         *string               `json:"terminal_at"`
	Authorization    *CallLogAuthorization `json:"authorization"`
}

var callReason = regexp.MustCompile("^[a-z][a-z0-9_:-]{0,95}$")

func LogReason(v *string) *string {
	if v != nil && !callReason.MatchString(*v) {
		unknown := "execution_reason_unavailable"
		return &unknown
	}
	return v
}

func (s CallLogStatus) Reply(received bool) string {
	if received {
		return "received"
	}
	if s.WaitEnded == nil && (s.Lifecycle == "queued" || s.Lifecycle == "dispatching" || s.Lifecycle == "running") {
		return "pending"
	}
	return "no_reply"
}

var failureMessages = map[string]string{
	"output_format_invalid":             "The Agent's output did not match the requested format.",
	"native_model_provider_timeout":     "Model provider request timed out. The Agent execution terminated.",
	"native_model_rate_limited":         "The model provider rate limit was reached.",
	"native_model_quota_exceeded":       "The available model quota was exhausted.",
	"native_model_authorization_failed": "The model request was not authorized.",
	"native_model_unavailable":          "The model provider is unavailable.",
	"native_model_not_found":            "The configured model could not be found.",
	"native_model_connection_failed":    "The Agent could not connect to the model provider.",
	"native_model_request_invalid":      "The model provider rejected the request as invalid.",
	"native_agent_run_limit_exceeded":   "The Agent reached its execution limit.",
	"native_binding_lost":               "The Agent lost access to its execution workspace.",
}

// Provider error bodies and internal exception text are never public messages.
func (s CallLogStatus) Messages() (status, failure string) {
	switch s.Lifecycle {
	case "stopped":
		if s.StopReason != nil {
			switch *s.StopReason {
			case "parent_closed", "app_stopped", "workflow_ended":
				return "Stopped because the parent run ended.", ""
			case "deadline_exceeded":
				return "Stopped because the execution deadline was reached.", ""
			}
		}
		return "The Agent execution was stopped.", ""
	case "stop_unconfirmed":
		return "A stop was requested, but no confirmation was received.", ""
	case "not_executed":
		return "The Agent did not start.", ""
	case "outcome_unknown":
		return "The execution outcome could not be confirmed.", ""
	case "failed":
		if s.Reason != nil {
			if msg := failureMessages[*s.Reason]; msg != "" {
				return msg, msg
			}
		}
		return "The Agent execution failed.", ""
	}
	return "", ""
}

func decodeLogValue(raw []byte) any {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return nil
	}
	return v
}

func PublicLogValue(safe, legacy []byte) any {
	value := decodeLogValue(safe)
	if value == nil {
		value = decodeLogValue(legacy)
	}
	return CallLogValue(value)
}

type CallInputGap struct {
	Reason    string `json:"reason"`
	Completed string `json:"completed_work"`
	Missing   string `json:"missing_input"`
	Artifacts []any  `json:"artifacts"`
}

func (s CallLogStatus) InputGap(raw []byte) *CallInputGap {
	if s.Lifecycle != "succeeded" || s.Reason == nil {
		return nil
	}
	switch *s.Reason {
	case "parent_input_timeout", "parent_input_unavailable", "parent_input_unconfirmed":
	default:
		return nil
	}
	v := decodeLogValue(raw)
	if text, ok := v.(string); ok {
		v = decodeLogValue([]byte(text))
	}
	if list, ok := v.([]any); ok && len(list) == 1 {
		v = list[0]
	}
	obj, _ := CallLogValue(v).(map[string]any)
	if obj["reason"] != *s.Reason {
		return nil
	}
	done, dOK := obj["completed_work"].(string)
	missing, mOK := obj["missing_input"].(string)
	artifacts, aOK := obj["artifacts"].([]any)
	if !dOK || !mOK || !aOK {
		return nil
	}
	return &CallInputGap{Reason: *s.Reason, Completed: done, Missing: missing, Artifacts: artifacts}
}

type logChunkEnd struct {
	seq int32
	end int
}

// PartialCallLog reconstructs a failed call only from the bounded public
// progress stream, including credentials that crossed a message boundary.
type PartialCallLog struct {
	text []rune
	ends []logChunkEnd
}

func (p *PartialCallLog) Full() bool { return len(p.text) >= logBudget }

func (p *PartialCallLog) Append(seq int32, payload []byte) {
	if p.Full() {
		return
	}
	var chunk struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(payload, &chunk) != nil || chunk.Text == "" {
		return
	}
	for _, r := range chunk.Text {
		p.text = append(p.text, r)
		if p.Full() {
			break
		}
	}
	p.ends = append(p.ends, logChunkEnd{seq, len(p.text)})
}

var redactedTail = regexp.MustCompile(`(\[redacted\])[A-Za-z0-9._~+/%=-]+`)

func (p *PartialCallLog) Result() (any, map[int32]bool) {
	if len(p.text) == 0 {
		return nil, nil
	}
	joined := string(p.text)
	protected := redactedTail.ReplaceAllString(callLogText(joined, 0), "$1")
	output := map[string]any{"text": protected}
	if protected == joined || !strings.Contains(protected, callRedacted) {
		return output, nil
	}
	safe := []rune(protected)
	left, right := 0, 0
	n := min(len(p.text), len(safe))
	for left < n && p.text[left] == safe[left] {
		left++
	}
	for right < n && p.text[len(p.text)-1-right] == safe[len(safe)-1-right] {
		right++
	}
	hidden := map[int32]bool{}
	start := 0
	for _, chunk := range p.ends {
		if chunk.end > left && start < len(p.text)-right {
			hidden[chunk.seq] = true
		}
		start = chunk.end
	}
	return output, hidden
}
