package domain

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

type CallAssociation struct {
	ID        string `json:"call_id"`
	Context   string `json:"context_id"`
	Root      string `json:"root_run_id"`
	Parent    string `json:"parent_run_id"`
	Snapshot  string `json:"snapshot_id"`
	Execution string `json:"native_run_id"`
}

type NativeReceipt struct {
	Association CallAssociation `json:"agent_call"`
	Fingerprint string          `json:"native_terminal_fingerprint"`
}

func (w CallWork) Association() CallAssociation {
	return CallAssociation{ID: w.ID, Context: w.Record.Context, Root: w.Parent.Root, Parent: w.Parent.ID, Snapshot: w.Record.Snapshot, Execution: w.Record.Execution}
}

func (w CallWork) InputValue() (any, error) {
	var v any
	d := json.NewDecoder(bytes.NewReader(w.Record.Input))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return nil, ErrCallJSON
	}
	return v, nil
}

// Use only the explicit task value for a child, never parent conversation
// history or implicit workflow variables.
func CallTask(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(value) != nil {
		return ""
	}
	return strings.TrimSpace(pyjson.Format(out.Bytes(), false))
}
