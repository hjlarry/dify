package domain_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSplitAgentInvestigation(t *testing.T) {
	const control = "38c4c395-c286-4c8e-983a-7281319f36bb"
	second := uuid.NewString()
	at := int64(0)
	query := "新的问题"
	first := knowledge.SpaceAttempt{ID: uuid.NewString(), Control: control, Command: "search", Outcome: "evidence", Started: &at, Elapsed: &at, Evidence: "first"}
	other := first
	other.ID, other.Control, other.Evidence = uuid.NewString(), second, "second"
	payload := domain.AgentInvestigation{ID: "00000000-0000-0000-0000-000000000001", Query: &query, Status: "completed", Attempts: []knowledge.SpaceAttempt{first, other}, AgentSpaceScope: domain.AgentSpaceScope{
		Context:  domain.AgentContext{Tracing: json.RawMessage(`{"value":"private"}`)},
		Bindings: []knowledge.SpaceBinding{{ID: "one", Name: "A", Control: control}, {ID: "two", Name: "B", Control: second}},
	}}
	jobs, err := payload.Split()
	if err != nil || len(jobs) != 2 {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if !job.Report.Valid(job.Control) || len(job.Report.Attempts) != 1 || job.Context.Tracing != nil {
			t.Fatal("mixed spaces or tracing")
		}
		entry := job.Report.Attempts[0]
		if entry.Receipts == nil || entry.Control != job.Control || entry.Control == control && (entry.Evidence != "first" || job.Report.ID != "eedcd722-48ea-516a-a601-b76c89541a90") {
			t.Fatal("unexpected payload")
		}
	}
	payload.Attempts[0], payload.Attempts[1] = other, first
	again, err := payload.Split()
	if err != nil || jobs[0].Report.ID != again[0].Report.ID || jobs[1].Report.ID != again[1].Report.ID {
		t.Fatal("unstable identifier")
	}
	payload.Attempts = []knowledge.SpaceAttempt{first, first}
	if _, err = payload.Split(); !errors.Is(err, knowledge.ErrInvalidReport) {
		t.Fatal("duplicate command accepted")
	}
	payload.Attempts = []knowledge.SpaceAttempt{}
	if jobs, err = payload.Split(); err != nil || len(jobs) != 0 {
		t.Fatal("empty report", err)
	}
	unknown := first
	unknown.Control = uuid.NewString()
	payload.Attempts = []knowledge.SpaceAttempt{unknown}
	if _, err = payload.Split(); !errors.Is(err, knowledge.ErrUnboundSpace) {
		t.Fatal("unbound space", err)
	}
	fp := strings.Repeat("z", 64)
	for _, bad := range []func(*knowledge.SpaceAttempt){
		func(a *knowledge.SpaceAttempt) { a.Command = "spaces" },
		func(a *knowledge.SpaceAttempt) { a.Started = nil },
		func(a *knowledge.SpaceAttempt) { a.Count = -1 },
		func(a *knowledge.SpaceAttempt) { a.Outcome = "failed" },
		func(a *knowledge.SpaceAttempt) { a.Receipts = []string{"kfs_short"} },
		func(a *knowledge.SpaceAttempt) { a.Evidence = strings.Repeat("文", 2001) },
		func(a *knowledge.SpaceAttempt) { a.Fingerprint = &fp },
	} {
		a := first
		bad(&a)
		payload.Attempts = []knowledge.SpaceAttempt{a}
		if _, err = payload.Split(); !errors.Is(err, knowledge.ErrInvalidReport) {
			t.Fatal("invalid attempt accepted")
		}
	}
}
