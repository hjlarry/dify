package domain

import (
	"encoding/json"
	"math"
	"strings"
)

const (
	ErrExecutionChanged CallError = "execution_changed"
	ErrDispatchStarted  CallError = "dispatch_already_started"
	ErrTerminalChanged  CallError = "terminal_changed"
)

type CallPermit struct {
	Parent    CallParent
	ID, Token string
}

type CallTerminal struct {
	Key, Status, Reason, Source, State string
	Output                             any
}

func (t CallTerminal) Fingerprint() (string, error) {
	if !CallText(t.Key, 255) {
		return "", ErrCallText
	}
	for _, s := range []string{t.Reason, t.State, t.Source} {
		if s != "" && !CallText(s, 96) {
			return "", ErrCallText
		}
	}
	var reason any
	if t.Reason != "" {
		reason = t.Reason
	}
	return CallFingerprint(map[string]any{"key": t.Key, "status": t.Status, "output": t.Output, "reason": reason})
}

func (t CallTerminal) Matches(format string) bool {
	switch format {
	case "":
		return true
	case "text":
		_, ok := t.Output.(string)
		return ok
	case "boolean":
		_, ok := t.Output.(bool)
		return ok
	case "json_array":
		_, ok := t.Output.([]any)
		return ok
	case "json_object":
		_, ok := t.Output.(map[string]any)
		return ok
	case "number":
		switch t.Output.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
			return true
		}
	}
	return false
}

func coerceCallOutput(value any, format string) any {
	text, ok := value.(string)
	if !ok || format == "" || format == "text" {
		return value
	}
	s := strings.TrimSpace(text)
	const fence = "\x60\x60\x60"
	if len(s) >= 6 && strings.HasPrefix(s, fence) && strings.HasSuffix(s, fence) {
		s = s[3 : len(s)-3]
		if len(s) >= 4 && strings.EqualFold(s[:4], "json") {
			s = s[4:]
		}
		s = strings.TrimSpace(s)
	}
	if !json.Valid([]byte(s)) {
		return value
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var parsed any
	if d.Decode(&parsed) != nil || !(CallTerminal{Output: parsed}).Matches(format) {
		return value
	}
	if n, ok := parsed.(json.Number); ok {
		if f, err := n.Float64(); err != nil || math.IsInf(f, 0) {
			return value
		}
	}
	return parsed
}

// Preserve the typed outcome and a stable reason, never backend exception text.
func NativeCallTerminal(e AgentEvent, format string) (CallTerminal, error) {
	t := CallTerminal{Key: "native:" + e.ID}
	if e.ID == "" {
		t.Key = "native:" + e.Type
	}
	switch e.Type {
	case "run_succeeded":
		t.Status = "succeeded"
		t.Output = coerceCallOutput(e.Data["output"], format)
		if gap, _ := e.Data["agent_call_input_gap_reason"].(string); gap == "parent_input_timeout" || gap == "parent_input_unavailable" || gap == "parent_input_unconfirmed" {
			t.Reason = gap
		}
	case "run_cancelled":
		t.Status, t.Reason, t.Source, t.State = "stopped", "native_cancelled", "native_run_event", "cancelled"
	case "run_failed":
		t.Status = "failed"
		t.Reason = nativeFailure(e)
	default:
		return CallTerminal{}, ErrAgentStream
	}
	return t, nil
}

func nativeFailure(e AgentEvent) string {
	if e.Data["error_type"] == "agent_run_limit_exceeded" {
		return "native_agent_run_limit_exceeded"
	}
	switch e.Data["reason"] {
	case "InvokeTimeoutError":
		return "native_model_provider_timeout"
	case "InvokeRateLimitError":
		return "native_model_rate_limited"
	case "AgentLLMQuotaExceededError", "QuotaExceededError":
		return "native_model_quota_exceeded"
	case "InvokeAuthorizationError", "PluginDaemonUnauthorizedError", "PluginPermissionDeniedError", "CredentialsValidateFailedError":
		return "native_model_authorization_failed"
	case "InvokeServerUnavailableError":
		return "native_model_unavailable"
	case "AgentLLMModelNotFoundError":
		return "native_model_not_found"
	case "InvokeConnectionError":
		return "native_model_connection_failed"
	case "InvokeBadRequestError":
		return "native_model_request_invalid"
	case "binding_lost":
		return "native_binding_lost"
	}
	return "native_execution_failed"
}
