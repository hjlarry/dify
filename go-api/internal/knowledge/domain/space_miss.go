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

type MissJob struct {
	Tenant, App, User, Role, SourceApp, Control string
	Event                                       RetrievalMiss
	Retries                                     int
	Receipt                                     string `json:"-"`
}

func (j MissJob) Access() SpaceAccess {
	caller := Caller{Tenant: j.Tenant, App: j.App, User: j.User, Role: j.Role, SourceApp: j.SourceApp}
	return SpaceAccess{SpacePrincipal: SpacePrincipal{Caller: caller, Channel: "workflow"}, Control: j.Control, Operation: WorkflowMissOperation}
}

func (j MissJob) Valid() bool {
	_, err := j.Access().Policy()
	return err == nil && j.Event.Valid() && j.Retries >= 0 && j.Retries <= 3 && (j.SourceApp == "" || j.Role == "end-user" && uuid.Validate(j.SourceApp) == nil)
}
