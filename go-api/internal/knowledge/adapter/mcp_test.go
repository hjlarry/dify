package adapter_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func knowledgeReader(t *testing.T, h http.HandlerFunc, timeout time.Duration) (*adapter.SpaceClient, domain.SpaceGrant) {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	c, err := adapter.NewSpaceClient(server.URL+"/prefix", timeout, 0, func(context.Context, domain.Caller, string) (domain.RetrievalCapability, error) {
		t.Error("unexpected workflow capability")
		return domain.RetrievalCapability{}, domain.ErrSpaceDenied
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	p := domain.SpacePrincipal{Caller: domain.Caller{Tenant: uuid.NewString(), User: uuid.NewString(), Role: "account"}, Channel: "interactive"}
	return c, domain.SpaceGrant{SpaceAccess: domain.SpaceAccess{SpacePrincipal: p, Operation: "listKnowledgeFs", Connection: uuid.NewString(), Control: uuid.NewString()}, Space: uuid.NewString(), Trace: "trace", Token: "short-lived"}
}

// spec: knowledge-agent-access/search-arguments
// spec: knowledge-agent-access/grep-browse-and-read-path-arguments
// spec: knowledge-agent-access/document-tool-arguments
// spec: knowledge-agent-access/tidy-findings-arguments
func TestSpaceKnowledgeRequests(t *testing.T) {
	const space = "11111111-1111-1111-1111-111111111111"
	const base = "/knowledge-spaces/" + space
	type obj = domain.Object
	for _, tt := range []struct {
		op, resource string
		args         obj
		uri, body    string
	}{
		{"batchSpaceSummaries", "", nil, "/internal/knowledge-spaces/product-summaries/batch", `{"knowledgeSpaceIds":["` + space + `"]}`},
		{"retrieveEvidence", "", obj{"query": "  term ", "mode": "deep", "maxResults": 2}, base + "/retrieval-tests", `{"includeText":true,"mode":"deep","query":"term"}`},
		{"retrieveEvidence", "", obj{"query": "term"}, base + "/retrieval-tests", `{"includeText":true,"query":"term"}`},
		{"listKnowledgeFs", "", nil, base + "/fs/ls?limit=50&path=%2Fknowledge", ""},
		{"grepKnowledgeFs", "", obj{"pattern": " &a=1 ", "path": "/x y", "cursor": "a+b"}, base + "/fs/grep?cursor=a%2Bb&limit=20&path=%2Fx+y&q=%26a%3D1&timeoutMs=6000", ""},
		{"catKnowledgeFs", "", obj{"path": "/data/test", "cursor": "c"}, base + "/fs/cat?cursor=c&path=%2Fdata%2Ftest", ""},
		{"openNodeKnowledgeFs", "", obj{"nodeId": "#锚"}, base + "/fs/open_node?nodeId=%23%E9%94%9A", ""},
		{"listLogicalDocuments", "", obj{"limit": 2, "cursor": "next"}, base + "/logical-documents?cursor=next&limit=2", ""},
		{"getLogicalDocument", "doc 1", obj{"documentId": "wrong"}, base + "/logical-documents/doc%201", ""},
		{"getDocumentOutline", "asset", obj{"documentId": "wrong"}, base + "/documents/asset/outline", ""},
		{"listDocumentChunks", "doc", obj{"revision": 3, "cursor": "x"}, base + "/documents/doc/revisions/3/chunks?cursor=x", ""},
		{"getTidySettings", "", nil, base + "/tidy/settings", ""},
		{"getTidySummary", "", nil, base + "/tidy/summary", ""},
		{"listTidyFindings", "", nil, base + "/tidy/findings?status=open", ""},
		{"listTidyFindings", "", obj{"kind": "conflict", "status": "resolved", "cursor": "c"}, base + "/tidy/findings?cursor=c&kind=conflict&status=resolved", ""},
	} {
		t.Run(tt.op, func(t *testing.T) {
			c, g := knowledgeReader(t, func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				if err != nil || r.RequestURI != "/prefix"+tt.uri || string(b) != tt.body || (r.Method == "POST") != (tt.body != "") || (r.Header.Get("Content-Type") == "application/json") != (tt.body != "") {
					t.Errorf("%s %s %s %v", r.Method, r.RequestURI, b, err)
				}
				if r.Header.Get("Authorization") != "Bearer short-lived" || r.Header.Get("X-Trace-Id") != "trace" || r.Header.Get("X-KnowledgeFS-Error-Contract") != "2" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("incorrect knowledge headers")
				}
				w.Header().Set("Content-Type", "application/vnd.knowledge+json; charset=utf-8")
				if tt.op == "retrieveEvidence" {
					_, _ = io.WriteString(w, `{"ok":true,"traceId":"t","items":[],"mode":"deep","metrics":{"totalMs":1}}`)
				} else {
					_, _ = io.WriteString(w, `{"ok":true}`)
				}
			}, 0)
			g.Space = space
			g.Operation = tt.op
			g.Resource = tt.resource
			if tt.op == "batchSpaceSummaries" {
				g.Batch = []string{g.Control}
				g.Spaces = []string{g.Space}
			}
			got, err := c.ReadKnowledge(t.Context(), g, tt.args)
			if err != nil || got["ok"] != true {
				t.Fatal(got, err)
			}
		})
	}
}

func TestSpaceKnowledgeBoundaries(t *testing.T) {
	var attempts atomic.Int32
	c, g := knowledgeReader(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("cursor") {
		case "bad":
			_, _ = io.WriteString(w, `{"leaked":true}[]`)
		case "missing":
			w.WriteHeader(404)
		case "html":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(404)
		case "rejected":
			w.WriteHeader(429)
			_, _ = io.WriteString(w, `{"error":"private"}`)
		case "huge":
			_, _ = io.WriteString(w, `{"secret":"`+strings.Repeat("x", 1<<20)+`"}`)
		case "redirect":
			http.Redirect(w, r, "/unexpected", http.StatusFound)
		default:
			t.Error("unexpected request")
		}
	}, 0)
	for _, f := range []func(*domain.SpaceGrant){
		func(s *domain.SpaceGrant) { s.Connection = "" },
		func(s *domain.SpaceGrant) { s.Operation = "getLogicalDocument"; s.Resource = "../all" },
		func(s *domain.SpaceGrant) { s.Operation = "getSettings" },
		func(s *domain.SpaceGrant) { s.Trace = "invalid\n" },
		func(s *domain.SpaceGrant) { s.Space = "bad" },
		func(s *domain.SpaceGrant) { s.Operation = "listDocumentChunks"; s.Resource = "doc" },
	} {
		bad := g
		f(&bad)
		if _, err := c.ReadKnowledge(t.Context(), bad, nil); err == nil {
			t.Fatal("invalid grant accepted")
		}
	}
	if _, err := c.ReadKnowledge(t.Context(), g, domain.Object{"path": strings.Repeat("汉", 4096)}); !errors.Is(err, domain.ErrSpaceRequest) {
		t.Fatal(err)
	}
	if attempts.Load() != 0 {
		t.Fatal("invalid access sent")
	}
	for cursor, status := range map[string]int{"bad": 0, "missing": 404, "html": 0, "rejected": 429, "huge": 0, "redirect": 0} {
		got, err := c.ReadKnowledge(t.Context(), g, domain.Object{"cursor": cursor})
		var public *domain.KnowledgeToolError
		if got != nil || err == nil || strings.Contains(err.Error(), "private") || status == 0 && !errors.Is(err, domain.ErrRetrieval) || status != 0 && (!errors.As(err, &public) || public.Status != status) {
			t.Fatal(cursor, got, err)
		}
	}
	if attempts.Load() != 6 {
		t.Fatal("followed redirect")
	}
	slow, grant := knowledgeReader(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, 50*time.Millisecond)
	if _, err := slow.ReadKnowledge(t.Context(), grant, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
