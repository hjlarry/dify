package domain

import (
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

const WorkflowMissOperation = "captureWorkflowFailedRetrieval"

// RetrievalMiss is the complete product payload. EventID survives redelivery
// while the capability and transport trace are issued anew on each attempt.
type RetrievalMiss struct {
	EventID string `json:"eventId"`
	Mode    string `json:"mode"`
	Query   string `json:"query"`
	Trace   string `json:"retrievalTraceId"`
}

func (m RetrievalMiss) Valid() bool {
	return uuid.Validate(m.EventID) == nil &&
		(m.Mode == "fast" || m.Mode == "deep" || m.Mode == "research") &&
		m.Query != "" && strings.TrimSpace(m.Query) == m.Query && utf8.ValidString(m.Query) && utf8.RuneCountInString(m.Query) <= 16000 &&
		m.Trace != "" && strings.TrimSpace(m.Trace) == m.Trace && utf8.ValidString(m.Trace) && utf8.RuneCountInString(m.Trace) <= 512
}
