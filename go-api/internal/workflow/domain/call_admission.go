package domain

import (
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

const (
	ErrCallOperation  CallError = "invalid_operation"
	ErrCallUUID       CallError = "invalid_uuid"
	ErrCallText       CallError = "invalid_text"
	ErrCallJSON       CallError = "invalid_json_payload"
	ErrCallReplay     CallError = "admission_changed"
	ErrCallInactive   CallError = "parent_not_active"
	ErrCallPin        CallError = "snapshot_unavailable"
	ErrCallBusy       CallError = "context_busy"
	ErrCallUnfinished CallError = "previous_call_not_finished"
	ErrCallLimit      CallError = "root_call_limit_reached"
	ErrCallWorkspace  CallError = "workspace_unavailable"
	ErrCallTemporary  CallError = "temporary_agents_disabled"
	ErrCallCapture    CallError = "temporary_configuration_unavailable"
)

type CallRequest struct {
	Key, Previous, Format, TaskName string
	Target                          CallTarget
	Input                           any
	Materials                       []string
}
type CallAdmission struct {
	CallRequest
	Digest, Fingerprint string
}
type CallReceipt struct {
	ID, Context string
}

func CallUUID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.String() == id
}
func CallText(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= limit
}
func CallFormat(name string) bool {
	switch name {
	case "", "text", "json_object", "json_array", "number", "boolean":
		return true
	}
	return false
}

func CallFingerprint(v any) (string, error) {
	raw, err := pyjson.CompactSorted(v)
	if err != nil {
		return "", ErrCallJSON
	}
	return sessionDigest(raw), nil
}

// Admission fingerprints include the optional format only when supplied.
// Otherwise old idempotency rows would become inaccessible after cutover.
func (r CallRequest) Prepare() (CallAdmission, error) {
	var empty CallAdmission
	if !CallText(r.Key, 255) {
		return empty, ErrCallText
	}
	if !CallUUID(r.Target.ID) || r.Previous != "" && !CallUUID(r.Previous) {
		return empty, ErrCallUUID
	}
	if r.Target.Kind != "dify" && r.Target.Kind != "temporary" || len(r.Materials) > 100 || !CallFormat(r.Format) {
		return empty, ErrCallOperation
	}
	if r.Materials == nil {
		r.Materials = []string{}
	}
	var previous any
	if r.Previous != "" {
		previous = r.Previous
	}
	payload := map[string]any{"target_kind": r.Target.Kind, "target_id": r.Target.ID, "input": r.Input, "materials": r.Materials, "previous_call_id": previous}
	if r.Format != "" {
		payload["output_format"] = r.Format
	}
	if r.Target.Kind == "temporary" && r.Previous == "" {
		r.TaskName = temporaryTaskName(r.TaskName)
		if r.TaskName != "" {
			payload["task_name"] = r.TaskName
		}
	} else {
		r.TaskName = ""
	}
	fingerprint, err := CallFingerprint(payload)
	if err != nil {
		return empty, err
	}
	digest := sessionDigest(r.Key)
	r.Key = ""
	return CallAdmission{CallRequest: r, Digest: digest, Fingerprint: fingerprint}, nil
}
