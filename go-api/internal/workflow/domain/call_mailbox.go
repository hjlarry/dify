package domain

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	ErrCallClaim      CallError = "context_claim_lost"
	ErrCallDispatch   CallError = "dispatch_claim_lost"
	ErrCallClosed     CallError = "call_no_longer_active"
	ErrMessageChanged CallError = "message_changed"
	ErrCallQuestion   CallError = "question_unavailable"
	ErrCallSequence   CallError = "question_sequence_required"
	ErrCallCursor     CallError = "invalid_event_cursor"
)

// CallRecord deliberately excludes dispatch and delivery credentials.
type CallRecord struct {
	Files []CallFile
	CallReceipt
	Target                                                                        CallTarget
	Status, Previous, Snapshot, Execution, TaskName, Format                       string
	Input, Output                                                                 json.RawMessage
	Materials                                                                     []string
	Deadline, Terminal, WaitEnded, StopRequested, StopConfirmed, CancelDispatched time.Time
	Reason, WaitReason, StopReason, StopSource, LastState                         string
	Consumed, CanSupplement                                                       bool
}

type CallMessage struct {
	Sequence    int32           `json:"sequence"`
	Kind        string          `json:"kind"`
	Payload     json.RawMessage `json:"payload"`
	Question    int32           `json:"question_sequence,omitempty"`
	Unavailable bool            `json:"unavailable,omitempty"`
	Materials   []string        `json:"material_ids,omitempty"`
}

type CallPage struct {
	Items  []CallMessage
	Cursor int32
	More   bool
}

type CallPost struct {
	Key, Kind              string
	Payload                any
	Materials              []string
	Question               int32
	Unavailable, Proactive bool
}

func (p CallPost) Fingerprint() (digest, fingerprint string, err error) {
	if !CallText(p.Key, 255) {
		return "", "", ErrCallText
	}
	switch p.Kind {
	case "supplement":
		if p.Question < 0 || p.Proactive && (p.Question != 0 || p.Unavailable) {
			return "", "", CallError("invalid_supplement")
		}
		text, isText := p.Payload.(string)
		if !p.Unavailable && len(p.Materials) == 0 && (p.Payload == nil || isText && strings.TrimSpace(text) == "") {
			return "", "", CallError("empty_supplement")
		}
		if p.Unavailable && len(p.Materials) > 0 {
			return "", "", CallError("unexpected_supplement_material")
		}
		if len(p.Materials) > 100 {
			return "", "", CallError("invalid_material_reference")
		}
	case "progress", "needs_input":
		if p.Question != 0 || p.Proactive || p.Unavailable || len(p.Materials) > 0 {
			return "", "", ErrCallOperation
		}
	default:
		return "", "", CallError("invalid_child_message_kind")
	}
	v := map[string]any{"kind": p.Kind, "payload": p.Payload}
	if len(p.Materials) > 0 {
		v["material_ids"] = p.Materials
	}
	fingerprint, err = CallFingerprint(v)
	return sessionDigest(p.Key), fingerprint, err
}

type ChildIdentity struct {
	ID, Token, Run string
}

func (c ChildIdentity) Valid() bool { return CallUUID(c.ID) && CallUUID(c.Token) && CallUUID(c.Run) }

type ChildRequest struct {
	ChildIdentity
	Action          string
	After, Question int32
	Post            CallPost
}

type ChildMailbox struct {
	Parent        CallParent
	State, Format string
	Sequence      int32
	Page          CallPage
}
