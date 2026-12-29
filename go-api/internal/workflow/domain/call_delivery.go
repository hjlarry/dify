package domain

import (
	"encoding/json"

	"github.com/google/uuid"
)

const (
	ErrCallReceipt    CallError = "delivery_claim_lost"
	ErrDeliveryCursor CallError = "invalid_delivery_cursor"
	ErrDeliveryAnchor CallError = "delivery_cursor_unavailable"
	ErrCallCheckpoint CallError = "checkpoint_changed"
)

type CallQuestion struct {
	ID       string `json:"call_id"`
	Sequence int32  `json:"sequence"`
}

type ResultReceipt struct {
	ID    string `json:"call_id"`
	Token string `json:"delivery_token"`
}

type CallUpdate struct {
	Files                                []CallFile
	Kind, ID, Token, Key, Status, Reason string
	Sequence                             int32
	Payload                              json.RawMessage
	Partial                              []CallMessage
}

type CallInbox struct {
	State, NextQuestion, NextCall string
	Active                        bool
	Results                       []CallUpdate
}

type CallPoll struct {
	Seen                     []CallQuestion
	Receipts                 []ResultReceipt
	Finalize                 bool
	AfterCall, AfterQuestion string
	After                    int32
}

func (poll CallPoll) Validate(p CallParent) error {
	if poll.After < 0 || poll.After != 0 && (!poll.Finalize || p.Call == "") ||
		poll.AfterCall != "" && (poll.AfterQuestion != "" || poll.Finalize) || poll.AfterQuestion != "" && poll.Finalize {
		return ErrDeliveryCursor
	}
	if poll.AfterCall != "" && !CallUUID(poll.AfterCall) || poll.AfterQuestion != "" && !CallUUID(poll.AfterQuestion) {
		return ErrCallUUID
	}
	if len(poll.Seen) > 4096 || len(poll.Receipts) > 4096 {
		return ErrCallOperation
	}
	for _, q := range poll.Seen {
		if !CallUUID(q.ID) {
			return ErrCallUUID
		}
		if q.Sequence <= 0 {
			return CallError("invalid_question_sequence")
		}
	}
	for _, r := range poll.Receipts {
		if !CallUUID(r.ID) || !CallUUID(r.Token) {
			return ErrCallUUID
		}
	}
	return nil
}

// Read receipts only from the trusted native snapshot that was saved with
// the parent session. A poll or HTTP payload cannot acknowledge a result.
func (p CallParent) SavedReceipts(native string, snapshot map[string]any) ([]ResultReceipt, error) {
	u, err := uuid.Parse(native)
	if err != nil || u.String() != p.Native {
		return nil, ErrCallReceipt
	}
	layers, _ := snapshot["layers"].(map[string]any)
	v, ok := layers["agent_call"]
	if !ok {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, ErrCallReceipt
	}
	var state struct {
		Run      string          `json:"run_id"`
		Receipts []ResultReceipt `json:"receipts"`
	}
	if json.Unmarshal(b, &state) != nil || state.Run != native {
		return nil, ErrCallReceipt
	}
	if err = (CallPoll{Receipts: state.Receipts}).Validate(p); err != nil {
		return nil, err
	}
	return state.Receipts, nil
}
