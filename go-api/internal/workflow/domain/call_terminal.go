package domain

import "encoding/json"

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
