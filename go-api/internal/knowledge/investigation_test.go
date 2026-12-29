package knowledge_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func TestAgentInvestigationDelivery(t *testing.T) {
	const op = "captureAgentKnowledgeInvestigation"
	p := domain.SpacePrincipal{Caller: domain.Caller{Tenant: uuid.NewString(), User: uuid.NewString(), App: uuid.NewString(), Role: "end-user"}, Channel: "agent"}
	fingerprint := strings.Repeat("a", 64)
	at := int64(0)
	control := uuid.NewString()
	report := domain.SpaceReport{ID: uuid.NewString(), Status: "completed", Query: "report", Attempts: []domain.SpaceAttempt{{ID: uuid.NewString(), Command: "grep", Control: control, Outcome: "evidence", Started: &at, Elapsed: &at, Fingerprint: &fingerprint, Receipts: []string{}}}}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var payload domain.SpaceReport
		if r.Method != "POST" || r.URL.Path != "/knowledge-spaces/physical/agent-investigations" || r.Header.Get("Authorization") != "Bearer private-cap" || r.Header.Get("X-Trace-Id") != "trace" || json.Unmarshal(raw, &payload) != nil || strings.Contains(string(raw), "private-cap") || payload.ID != report.ID || len(payload.Attempts) != 1 {
			t.Error("incorrect delivery")
			return
		}
		switch payload.Answer {
		case "reject":
			w.WriteHeader(403)
		case "busy":
			w.WriteHeader(429)
		case "unavailable":
			w.WriteHeader(503)
		case "oversize":
			_, _ = io.WriteString(w, strings.Repeat(" ", 64<<10)+"{}")
		case "broken":
			_, _ = io.WriteString(w, "[")
		default:
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer server.Close()
	revision := fingerprint
	issued := 0
	g, err := usecase.NewSpaceGateway(server.URL, func(_ context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
		if a.Control != control || a.Operation != op || a.SpacePrincipal != p {
			t.Fatal("wrong scope")
		}
		issued++
		return domain.SpaceGrant{SpaceAccess: a, Space: "physical", Trace: "trace", Token: "private-cap", Fingerprint: revision}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	client, err := adapter.NewSpaceClient(server.URL, 0, 0, func(context.Context, domain.Caller, string) (domain.RetrievalCapability, error) {
		t.Fatal("used retrieval capability for investigation")
		return domain.RetrievalCapability{}, domain.ErrRetrieval
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	s := usecase.Service{Spaces: g, SendInvestigation: client.CaptureInvestigation}
	check := func(answer string, want error) {
		t.Helper()
		report.Answer = answer
		if got := s.CaptureInvestigation(t.Context(), p, control, report); got != want {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	check("answer", nil)
	check("reject", domain.ErrInvestigationRejected)
	for _, v := range []string{"busy", "unavailable", "oversize", "broken"} {
		check(v, domain.ErrRetrieval)
	}
	revision = strings.Repeat("b", 64)
	check("answer", domain.ErrReportRevoked)
	report.Attempts[0].Fingerprint = nil
	check("answer", domain.ErrReportRevoked)
	report.Attempts[0].Outcome = "error"
	check("answer", nil)
	report.Attempts[0].Control = uuid.NewString()
	check("answer", domain.ErrInvalidReport)
	if calls.Load() != 7 || issued != 9 {
		t.Fatal(calls.Load(), issued)
	}
}
