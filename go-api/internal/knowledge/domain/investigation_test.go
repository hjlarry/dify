package domain

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestSpaceReportBoundaries(t *testing.T) {
	control := uuid.NewString()
	stamp := int64(0)
	token := strings.Repeat("b", 64)
	a := SpaceAttempt{ID: uuid.NewString(), Control: control, Command: "search", Query: "退款", Started: &stamp, Elapsed: &stamp, Outcome: "evidence", Receipts: []string{"kfs_" + strings.Repeat("a", 32)}, Fingerprint: &token, Evidence: strings.Repeat("文", 2000)}
	r := SpaceReport{ID: uuid.NewString(), Query: "query", Status: "completed", Attempts: []SpaceAttempt{a}}
	if !r.Valid(control) || r.Valid(uuid.NewString()) {
		t.Fatal("report scope")
	}
	for name, mutate := range map[string]func(*SpaceAttempt){
		"receipt":             func(x *SpaceAttempt) { x.Receipts = []string{"external"} },
		"fingerprint":         func(x *SpaceAttempt) { x.Fingerprint = &x.ID },
		"unsupported command": func(x *SpaceAttempt) { x.Command = "spaces" },
		"elapsed":             func(x *SpaceAttempt) { x.Elapsed = nil },
		"length":              func(x *SpaceAttempt) { x.Evidence += "文" },
		"count":               func(x *SpaceAttempt) { x.Count = -1 },
	} {
		b := a
		mutate(&b)
		r.Attempts = []SpaceAttempt{b}
		if r.Valid(control) {
			t.Errorf("accepted invalid %s", name)
		}
	}
	r.Attempts = []SpaceAttempt{a, a}
	if r.Valid(control) {
		t.Fatal("duplicate attempt")
	}
	r.Attempts = nil
	if r.Valid(control) {
		t.Fatal("empty report")
	}
}
