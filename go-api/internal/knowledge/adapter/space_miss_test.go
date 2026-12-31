package adapter_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestWorkflowMissProtocol(t *testing.T) {
	ctx := t.Context()
	caller := domain.Caller{Tenant: uuid.NewString(), App: uuid.NewString(), Role: "end-user", User: uuid.NewString()}
	g := domain.SpaceGrant{SpaceAccess: domain.SpaceAccess{SpacePrincipal: domain.SpacePrincipal{Caller: caller, Channel: "workflow"}, Control: uuid.NewString(), Operation: domain.WorkflowMissOperation}, Space: uuid.NewString(), Trace: "grant-trace", Token: "grant"}
	m := domain.RetrievalMiss{EventID: uuid.NewString(), Query: strings.Repeat("🔥", 16000), Mode: "deep", Trace: strings.Repeat("测", 512)}
	var calls atomic.Int32
	answer := `{"failedQueryId":"` + uuid.NewString() + `","verdict":"retrieval-miss","badCaseId":"` + uuid.NewString() + `"}`
	for _, tc := range []struct {
		status int
		result string
		want   error
	}{
		{200, answer, nil}, {200, `{"failed_query_id":"` + uuid.NewString() + `","verdict":"coverage-gap"}`, nil},
		{200, `{}`, domain.ErrSpaceRequest}, {200, strings.Repeat("x", 65537), domain.ErrRetrieval},
		{403, "", domain.ErrSpaceRequest}, {409, "", domain.ErrSpaceRequest}, {429, "", domain.ErrRetrieval}, {503, "", domain.ErrRetrieval},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var got domain.Object
			if r.Method != "POST" || r.URL.Path != "/knowledge-spaces/"+g.Space+"/failed-queries/workflow-retrieval-misses" ||
				r.Header.Get("Authorization") != "Bearer grant" || r.Header.Get("X-Trace-Id") != g.Trace || r.Header.Get(domain.ImageGrantHeader) != "" ||
				json.Unmarshal(raw, &got) != nil || len(got) != 4 || got["eventId"] != m.EventID || got["query"] != m.Query || got["retrievalTraceId"] != m.Trace || got["mode"] != m.Mode {
				t.Error("invalid workflow miss request")
			}
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.result)
		}))
		c, err := adapter.NewSpaceClient(srv.URL, 0, 0, func(context.Context, domain.Caller, string) (domain.RetrievalCapability, error) {
			return domain.RetrievalCapability{}, domain.ErrSpaceDenied
		})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.CaptureRetrievalMiss(ctx, g, m); !errors.Is(err, tc.want) {
			t.Fatal(tc.status, err)
		}
		for _, kind := range []string{"interactive", "agent", "service"} {
			bad := g
			bad.Channel = kind
			if !errors.Is(c.CaptureRetrievalMiss(ctx, bad, m), domain.ErrSpaceRequest) {
				t.Fatal(kind)
			}
		}
		bad := m
		bad.Query += "a"
		if !errors.Is(c.CaptureRetrievalMiss(ctx, g, bad), domain.ErrSpaceRequest) {
			t.Fatal("oversize query")
		}
		c.Close()
		srv.Close()
	}
	if calls.Load() != 8 {
		t.Fatal(calls.Load())
	}
}
