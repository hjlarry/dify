package domain

import (
	"encoding/json"

	"github.com/google/uuid"
)

type CallLogOrigin struct {
	Principal
	Mode, Run, Node, Execution               string
	Agent, Conversation, Message, SourceCall string
}

type NativeLogTarget struct {
	Agent        string     `json:"agent_id"`
	Conversation string     `json:"conversation_id"`
	Message      string     `json:"message_id"`
	Execution    string     `json:"execution_id"`
	Status       string     `json:"status"`
	Usage        *CallUsage `json:"usage"`
}

type LogDelivery struct {
	Name, Key string
	Size      int64
}

// Native logs bridge two separate access scopes. A matching message UUID
// alone does not establish that this execution belongs to this call.
func (a CallAssociation) VerifyLog(metadata string, snapshot *string) (string, bool) {
	var receipt struct {
		AgentCall struct {
			ID        string          `json:"call_id"`
			Context   string          `json:"context_id"`
			Root      string          `json:"root_run_id"`
			Parent    string          `json:"parent_run_id"`
			Snapshot  json.RawMessage `json:"snapshot_id"`
			Execution string          `json:"native_run_id"`
		} `json:"agent_call"`
		Fingerprint *string `json:"native_terminal_fingerprint"`
	}
	if json.Unmarshal([]byte(metadata), &receipt) != nil {
		return "", false
	}
	link := receipt.AgentCall
	if a.ID != link.ID || a.Context != link.Context || a.Root != link.Root || a.Parent != link.Parent {
		return "", false
	}
	if snapshot == nil {
		if string(link.Snapshot) != "null" {
			return "", false
		}
	} else {
		var recorded *string
		if json.Unmarshal(link.Snapshot, &recorded) != nil || recorded == nil || *recorded != *snapshot {
			return "", false
		}
	}
	expected, err := uuid.Parse(a.Execution)
	if err != nil {
		return "", false
	}
	actual, err := uuid.Parse(link.Execution)
	if err != nil || expected != actual {
		return "", false
	}
	return actual.String(), true
}
